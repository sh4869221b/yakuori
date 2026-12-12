package model

import (
	"context"
	"errors"
	"runtime"
	"sync"

	"github.com/townsendmerino/aikit/v2/linalg"
)

func parallelRows(rows int, run func(start, end int) error) error {
	workers := min(rows, runtime.GOMAXPROCS(0))
	if workers == 1 {
		return run(0, rows)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := range workers {
		wg.Go(func() { errs[i] = run(i*rows/workers, (i+1)*rows/workers) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// Convert one row per worker at a time. Expanding a 31B checkpoint into a
// dense float32 table before quantization would exceed the host's memory.
func quantize(ctx context.Context, rows, cols int, table bool, read func(int, []float32) error) (Matrix, error) {
	const group = 32
	nScale := (cols + group - 1) / group
	rowBytes := (cols + 1) / 2
	var q4 []byte
	var scales16 []uint16
	var q8 []int8
	var scales8 []float32
	if table {
		q8, scales8 = make([]int8, rows*cols), make([]float32, rows)
	} else {
		q4, scales16 = make([]byte, rows*rowBytes), make([]uint16, rows*nScale)
	}
	err := parallelRows(rows, func(start, end int) error {
		buf := make([]float32, cols)
		scale := make([]float32, nScale)
		for i := start; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := read(i*cols, buf); err != nil {
				return err
			}
			if table {
				scales8[i] = linalg.QuantizeRowInt8(buf, q8[i*cols:(i+1)*cols])
			} else {
				linalg.QuantizeGroupInt4Row(buf, cols, group, q4[i*rowBytes:(i+1)*rowBytes], scale)
				linalg.F32ToF16Slice(scales16[i*nScale:(i+1)*nScale], scale)
			}
		}
		return nil
	})
	if err != nil {
		return Matrix{}, err
	}
	if table {
		return Matrix{WeightMat: linalg.WrapInt8(q8, scales8, rows, cols, true)}, nil
	}
	w, _ := linalg.WrapInt4(q4, scales16, rows, cols, group, linalg.LayoutCanonical)
	return Matrix{WeightMat: w}, nil
}
