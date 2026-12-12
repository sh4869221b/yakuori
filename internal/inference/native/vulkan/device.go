//go:build gpu && linux && amd64

package vulkan

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

//go:generate glslc --target-env=vulkan1.2 -O kernels.comp -o kernels.spv

//go:embed kernels.spv
var shader []byte

const (
	computeStage    = 0x20
	computePipeline = 0x800
	hostPipeline    = 0x4000
	shaderRead      = 0x20
	shaderWrite     = 0x40
	hostRead        = 0x2000
	local           = 1
	visible         = 2
	coherent        = 4
	cached          = 8
)

type buffer struct {
	id, memory handle
	base       uint64
	mapping    pointer
	size       uint64
}

type Device struct {
	Name, Driver                                  string
	vk                                            api
	lib                                           uintptr
	instance, device, queue, shader, layout, pool handle
	memory                                        memoryProperties
	available                                     [16]uint64
	subgroup                                      uint32
	buffers                                       []buffer
	pipelines                                     map[pipelineKey]handle
	commands                                      map[pass]handle
	config                                        model.Config
	capacity, position                            int
	graph                                         graph
	input                                         []uint32
	logits                                        []float32
}

func New(ctx context.Context, w *model.Weights, capacity int) (_ *Device, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if capacity <= 0 || capacity > w.Config.MaxPositions {
		return nil, errors.New("invalid Vulkan context")
	}
	d := &Device{config: w.Config, capacity: capacity, position: -1, pipelines: make(map[pipelineKey]handle), commands: make(map[pass]handle)}
	defer func() {
		if err != nil {
			err = errors.Join(err, d.Close())
		}
	}()
	if err = d.open(); err != nil {
		return nil, err
	}
	if err = d.upload(ctx, w); err != nil {
		return nil, err
	}
	return d, nil
}

func cText(s []byte) string {
	if i := bytes.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return string(s)
}

func (d *Device) open() error {
	lib, err := purego.Dlopen("libvulkan.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return err
	}
	d.lib = lib
	vk := &d.vk
	if err = vk.bind(lib); err != nil {
		return err
	}
	const version12 = 1<<22 | 2<<12
	app := applicationInfo{header: header{kind: 0}, apiVersion: version12}
	create := instanceInfo{header: header{kind: 1}, app: &app}
	if err = vk.CreateInstance(&create, nil, &d.instance).check("create instance"); err != nil {
		return err
	}
	var count uint32
	if err = vk.EnumeratePhysicalDevices(d.instance, &count, nil).check("list devices"); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("expected one visible Vulkan adapter, found %d", count)
	}
	var gpu handle
	if err = vk.EnumeratePhysicalDevices(d.instance, &count, &gpu).check("get adapter"); err != nil {
		return err
	}
	sub := subgroupProperties{header: header{kind: 1000094000}}
	driver := driverProperties{header: header{kind: 1000196000, next: pointer(&sub)}}
	props := properties{header: header{kind: 1000059001, next: pointer(&driver)}}
	vk.GetPhysicalDeviceProperties2(gpu, &props)
	if props.vendor != 0x1002 || props.kind != 2 || props.version < version12 {
		return errors.New("Vulkan 1.2 discrete AMD adapter required")
	}
	if (sub.size != 32 && sub.size != 64) || sub.stages&computeStage == 0 || sub.operations&4 == 0 {
		return fmt.Errorf("AMD compute subgroup arithmetic unavailable (size %d)", sub.size)
	}
	d.subgroup = sub.size
	d.Name, d.Driver = cText(props.name[:]), cText(driver.name[:])+" "+cText(driver.info[:])
	budget := memoryBudget{header: header{kind: 1000237000}}
	d.memory.header = header{kind: 1000059006, next: pointer(&budget)}
	vk.GetPhysicalDeviceMemoryProperties2(gpu, &d.memory)
	d.memory.next = nil
	for i := range d.memory.heapCount {
		limit := d.memory.heaps[i].size
		if budget.budget[i] != 0 {
			limit = min(limit, budget.budget[i])
		}
		d.available[i] = limit - min(limit, budget.usage[i])
	}
	vk.GetPhysicalDeviceQueueFamilyProperties(gpu, &count, nil)
	families := make([]queueFamily, count)
	vk.GetPhysicalDeviceQueueFamilyProperties(gpu, &count, unsafe.SliceData(families))
	family := -1
	for i, f := range families {
		if f.flags&2 != 0 && f.count > 0 {
			family = i
			// Prefer a dedicated compute queue when one is available.
			if f.flags&1 == 0 {
				break
			}
		}
	}
	if family < 0 {
		return errors.New("no Vulkan compute queue")
	}
	priority := float32(1)
	q := queueInfo{header: header{kind: 2}, family: uint32(family), count: 1, priority: &priority}
	addr := addressFeatures{header: header{kind: 1000257000}, enabled: 1}
	dev := deviceInfo{header: header{kind: 3, next: pointer(&addr)}, count: 1, queues: &q}
	if err = vk.CreateDevice(gpu, &dev, nil, &d.device).check("create device with buffer addresses"); err != nil {
		return err
	}
	vk.GetDeviceQueue(d.device, q.family, 0, &d.queue)
	pool := poolInfo{header: header{kind: 39}, family: q.family}
	if err = vk.CreateCommandPool(d.device, &pool, nil, &d.pool).check("create command pool"); err != nil {
		return err
	}
	code := shaderInfo{header: header{kind: 16}, size: uintptr(len(shader)), code: unsafe.SliceData(shader)}
	if err = vk.CreateShaderModule(d.device, &code, nil, &d.shader).check("load compute shader"); err != nil {
		return err
	}
	r := pushRange{stage: computeStage, size: uint32(unsafe.Sizeof(push{}))}
	layout := layoutInfo{header: header{kind: 30}, rangeCount: 1, ranges: &r}
	return vk.CreatePipelineLayout(d.device, &layout, nil, &d.layout).check("create kernel layout")
}

// On Radeon with Resizable BAR the CPU can write directly into coherent
// device-local memory. Only final logits use a cached host readback buffer.
func (d *Device) allocate(n uint64, readback bool) (buffer, error) {
	vk := &d.vk
	d.buffers = append(d.buffers, buffer{size: n})
	b := &d.buffers[len(d.buffers)-1]
	create := bufferInfo{header: header{kind: 12}, size: n, usage: 0x20000 | 0x20}
	if err := vk.CreateBuffer(d.device, &create, nil, &b.id).check("create storage buffer"); err != nil {
		return buffer{}, err
	}
	var req memoryRequirements
	vk.GetBufferMemoryRequirements(d.device, b.id, &req)
	want := uint32(local | visible | coherent)
	if readback {
		want = visible | coherent | cached
	}
	for i := range d.memory.typeCount {
		t := d.memory.types[i]
		if req.types&(1<<i) == 0 || t.flags&want != want || req.size > d.available[t.heap] {
			continue
		}
		flags := allocationFlags{header: header{kind: 1000060000}, flags: 2}
		alloc := allocationInfo{header: header{kind: 5, next: pointer(&flags)}, size: req.size, index: i}
		if err := vk.AllocateMemory(d.device, &alloc, nil, &b.memory).check("allocate resident memory"); err != nil {
			return buffer{}, err
		}
		d.available[t.heap] -= req.size
		if err := vk.BindBufferMemory(d.device, b.id, b.memory, 0).check("bind storage buffer"); err != nil {
			return buffer{}, err
		}
		if err := vk.MapMemory(d.device, b.memory, 0, n, 0, &b.mapping).check("map storage buffer"); err != nil {
			return buffer{}, err
		}
		info := addressInfo{header: header{kind: 1000244001}, buffer: b.id}
		b.base = vk.GetBufferDeviceAddress(d.device, &info)
		if b.base == 0 {
			return buffer{}, errors.New("no Vulkan buffer device address")
		}
		return *b, nil
	}
	return buffer{}, fmt.Errorf("insufficient compatible Vulkan memory for %d bytes (requires host-visible VRAM and cached readback)", n)
}

func (d *Device) Close() error {
	vk := &d.vk
	if d.device != 0 {
		vk.DestroyCommandPool(d.device, d.pool, nil)
		for _, pipeline := range d.pipelines {
			vk.DestroyPipeline(d.device, pipeline, nil)
		}
		vk.DestroyPipelineLayout(d.device, d.layout, nil)
		vk.DestroyShaderModule(d.device, d.shader, nil)
		for _, b := range d.buffers {
			if b.mapping != nil {
				vk.UnmapMemory(d.device, b.memory)
			}
			vk.DestroyBuffer(d.device, b.id, nil)
			vk.FreeMemory(d.device, b.memory, nil)
		}
		vk.DestroyDevice(d.device, nil)
		d.device = 0
	}
	if d.instance != 0 {
		vk.DestroyInstance(d.instance, nil)
		d.instance = 0
	}
	if d.lib != 0 {
		lib := d.lib
		d.lib = 0
		return purego.Dlclose(lib)
	}
	return nil
}
