//go:build gpu && linux && amd64

package vulkan

import (
	"context"
	"errors"
	"math"
	"unsafe"
)

// Batch is the maximum prompt tile. Unlike decoding, prefill shares a weight
// read across several token positions and computes logits only for the last.
const Batch = 32

const (
	embedOp = iota
	projectOp
	normOp
	ropeOp
	attentionOp
	swiGLUOp
	convOp
	deltaOp
)

// These two layouts match the specialization constants and Push in kernels.comp.
type pipelineKey struct{ op, format, tile uint32 }
type push struct {
	control, a, b, c, d, e, f, g, h, i uint64
	u                                  [12]uint32
}

func (d *Device) pipeline(key pipelineKey) (handle, error) {
	if pipeline := d.pipelines[key]; pipeline != 0 {
		return pipeline, nil
	}
	entries := [3]specEntry{{0, 0, 4}, {1, 4, 4}, {2, 8, 4}}
	spec := specialization{3, &entries[0], unsafe.Sizeof(key), &key}
	name := [5]byte{'m', 'a', 'i', 'n', 0}
	stage := stageInfo{header: header{kind: 18}, stage: computeStage, module: d.shader, name: &name[0], spec: &spec}
	create := pipelineInfo{header: header{kind: 29}, stage: stage, layout: d.layout, baseIndex: -1}
	var pipe handle
	if err := d.vk.CreateComputePipelines(d.device, 0, 1, &create, nil, &pipe).check("compile kernel"); err != nil {
		return 0, err
	}
	d.pipelines[key] = pipe
	return pipe, nil
}

type pass struct {
	count int
	final bool
}
type recording struct {
	*Device
	cmd, bound handle
	err        error
}

func (r *recording) barrier(toStage, toAccess uint32) {
	b := memoryBarrier{header: header{kind: 46}, src: shaderWrite, dst: toAccess}
	r.vk.CmdPipelineBarrier(r.cmd, computePipeline, toStage, 0, 1, &b, 0, nil, 0, nil)
}

func (r *recording) dispatch(op, format, tile, x, y int, p push) {
	if r.err != nil {
		return
	}
	pipe, err := r.pipeline(pipelineKey{uint32(op), uint32(format), uint32(tile)})
	if err != nil {
		r.err = err
		return
	}
	if r.bound != pipe {
		r.vk.CmdBindPipeline(r.cmd, 1, pipe)
		r.bound = pipe
	}
	p.control = r.graph.control
	r.vk.CmdPushConstants(r.cmd, r.layout, computeStage, 0, uint32(unsafe.Sizeof(p)), &p)
	// The output vocabulary can exceed the Vulkan limit on the X dimension.
	z := (x + 65534) / 65535
	r.vk.CmdDispatch(r.cmd, uint32((x+z-1)/z), uint32(y), uint32(z))
	r.barrier(computePipeline, shaderRead|shaderWrite)
}

func (r *recording) project(m matrix, src, dst, bias uint64, n, stride, offset int) {
	tile := 1
	groups := 128 / int(r.subgroup)
	if n > 1 && m.rows%4 == 0 {
		tile = 8
		groups *= 4
	}
	p := push{a: m.data, b: m.scales, c: src, d: dst, e: bias}
	p.u[0], p.u[1], p.u[2], p.u[3], p.u[4] = uint32(m.cols), uint32(m.rows), uint32(stride), uint32(offset), uint32(n)
	if bias != 0 {
		p.u[5] = 1
	}
	r.dispatch(projectOp, m.kind, tile, (m.rows+groups-1)/groups, (n+tile-1)/tile, p)
}

func (r *recording) norm(src, scale, dst uint64, n int, residual bool) {
	p := push{a: src, b: scale, c: dst}
	p.u[0], p.u[1] = uint32(r.config.Hidden), math.Float32bits(r.config.Epsilon)
	if residual {
		p.u[2] = 1
	}
	if scale != 0 {
		p.u[3] = 1
	}
	r.dispatch(normOp, 0, 1, n, 1, p)
}

func (r *recording) attention(l *layer, n int) {
	c, g := r.config, &r.graph
	q, k := c.Heads*c.HeadDim, c.KVHeads*c.HeadDim
	gated := c.ModelType == "qwen35"
	if gated {
		q *= 2
	}
	stride := q + 2*k
	if l.qkv.rows > 0 {
		r.project(l.qkv, g.normalized, g.projection, 0, n, stride, 0)
	} else {
		r.project(l.q, g.normalized, g.projection, l.qbias, n, stride, 0)
		r.project(l.k, g.normalized, g.projection, l.kbias, n, stride, q)
		r.project(l.v, g.normalized, g.projection, l.vbias, n, stride, q+k)
	}
	p := push{a: g.projection, b: l.qnorm, c: l.knorm, d: l.rope, e: l.keys, f: l.values}
	p.u = [12]uint32{uint32(c.HeadDim), uint32(c.Heads), uint32(c.KVHeads), uint32(c.RotaryDim), uint32(l.slots), uint32(l.window), math.Float32bits(l.ropeScale), math.Float32bits(c.Epsilon)}
	if gated {
		p.u[8] = 1
	}
	if l.qnorm != 0 {
		p.u[9] = 1
	}
	r.dispatch(ropeOp, 0, 1, c.Heads+c.KVHeads, n, p)
	p.b = g.attention
	r.dispatch(attentionOp, 0, 1, c.Heads, n, p)
}

func (r *recording) recurrent(l *layer, n int) {
	c, g, s := r.config, &r.graph, l.ssm
	width := c.SSMHeads * c.SSMHeadDim
	r.project(l.qkv, g.normalized, g.projection, 0, n, 3*width, 0)
	r.project(s.gate, g.normalized, g.gate, 0, n, width, 0)
	r.project(s.alpha, g.normalized, g.alpha, 0, n, c.SSMHeads, 0)
	r.project(s.beta, g.normalized, g.beta, 0, n, c.SSMHeads, 0)
	conv := push{a: g.projection, b: s.conv, c: s.history, d: g.mixed}
	conv.u[0], conv.u[1] = uint32(3*width), uint32(c.ConvKernel)
	r.dispatch(convOp, 0, 1, (3*width+127)/128, 1, conv)
	p := push{a: g.mixed, b: g.alpha, c: g.beta, d: s.dt, e: s.a, f: s.state, g: s.norm, h: g.gate, i: g.attention}
	p.u[0], p.u[1], p.u[2] = uint32(c.SSMHeadDim), uint32(c.SSMHeads), math.Float32bits(c.Epsilon)
	r.dispatch(deltaOp, 0, 1, c.SSMHeads, 1, p)
}

// Record one reusable command buffer per prompt length. Positions and token
// IDs are read at submission time, so no driver calls are needed per layer
// during steady-state decoding.
func (d *Device) record(ctx context.Context, pass pass) (_ handle, err error) {
	if cmd := d.commands[pass]; cmd != 0 {
		return cmd, nil
	}
	r := recording{Device: d}
	info := commandInfo{header: header{kind: 40}, pool: d.pool, count: 1}
	if err := d.vk.AllocateCommandBuffers(d.device, &info, &r.cmd).check("allocate commands"); err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			d.vk.FreeCommandBuffers(d.device, d.pool, 1, &r.cmd)
		}
	}()
	begin := beginInfo{header: header{kind: 42}}
	if err := d.vk.BeginCommandBuffer(r.cmd, &begin).check("begin commands"); err != nil {
		return 0, err
	}
	c, g, n := d.config, &d.graph, pass.count
	r.barrier(computePipeline, shaderRead|shaderWrite)
	p := push{a: g.embed.data, b: g.embed.scales, c: g.x}
	p.u[0] = uint32(c.Hidden)
	r.dispatch(embedOp, g.embed.kind, 1, (c.Hidden+511)/512, n, p)
	for i := range g.layers {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		l := &g.layers[i]
		r.norm(g.x, l.attnNorm, g.normalized, n, false)
		if l.ssm != nil {
			r.recurrent(l, n)
		} else {
			r.attention(l, n)
		}
		r.project(l.out, g.attention, g.projected, 0, n, c.Hidden, 0)
		r.norm(g.projected, l.postAttn, g.x, n, true)
		r.norm(g.x, l.ffnNorm, g.normalized, n, false)
		if l.gateUp.rows != 0 {
			r.project(l.gateUp, g.normalized, g.hidden, 0, n, 2*c.Intermediate, 0)
		} else {
			r.project(l.gate, g.normalized, g.hidden, 0, n, 2*c.Intermediate, 0)
			r.project(l.up, g.normalized, g.hidden, 0, n, 2*c.Intermediate, c.Intermediate)
		}
		p := push{a: g.hidden, b: g.activated}
		p.u[0] = uint32(c.Intermediate)
		r.dispatch(swiGLUOp, 0, 1, (c.Intermediate+127)/128, n, p)
		r.project(l.down, g.activated, g.projected, 0, n, c.Hidden, 0)
		r.norm(g.projected, l.postFFN, g.x, n, true)
		if r.err != nil {
			return 0, r.err
		}
	}
	if pass.final {
		r.norm(g.x+uint64(4*(n-1)*c.Hidden), g.norm, g.normalized, 1, false)
		r.project(g.output, g.normalized, g.logits, 0, 1, c.Vocab, 0)
		r.barrier(hostPipeline, hostRead)
	}
	if r.err != nil {
		return 0, r.err
	}
	if err := d.vk.EndCommandBuffer(r.cmd).check("end commands"); err != nil {
		return 0, err
	}
	d.commands[pass] = r.cmd
	return r.cmd, nil
}

func (d *Device) Forward(ctx context.Context, ids []int, pos int) ([]float32, error) {
	if len(ids) == 0 || pos < 0 || pos != 0 && pos != d.position || len(ids) > d.capacity-pos {
		return nil, errors.New("invalid Vulkan sequence or context limit")
	}
	d.position = -1
	for len(ids) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(len(ids), Batch)
		d.input[0], d.input[1] = uint32(pos), uint32(n)
		for i, id := range ids[:n] {
			if id < 0 || id >= d.config.Vocab {
				return nil, errors.New("token outside Vulkan embedding table")
			}
			d.input[2+i] = uint32(id)
		}
		cmd, err := d.record(ctx, pass{n, len(ids) == n})
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		submit := submitInfo{header: header{kind: 4}, count: 1, commands: &cmd}
		if err := d.vk.QueueSubmit(d.queue, 1, &submit, 0).check("submit compute"); err != nil {
			return nil, err
		}
		// Always wait for the in-flight batch before cancellation or Close can
		// release the mappings that the shader still references.
		if err := d.vk.QueueWaitIdle(d.queue).check("wait for compute"); err != nil {
			return nil, err
		}
		pos += n
		ids = ids[n:]
	}
	d.position = pos
	return d.logits, ctx.Err()
}
