//go:build rocm && linux && amd64

// Package rocm runs the resident decoder on AMD GPUs using HIP and HIPRTC.
package rocm

import (
	"bytes"
	_ "embed"
	"fmt"
	"reflect"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/sh4869221b/yakuori/internal/inference/native/internal/resident"
)

type handle uintptr
type status int32

const (
	hipStreamNonBlocking        = 1
	hipHostMallocMapped         = 2
	hipStreamCaptureModeRelaxed = 2
)

// Linux/amd64 HIP module API. Only pinned, HIP-owned storage participates
// in asynchronous transfers. Kernel launches copy argument values on return.
type hipAPI struct {
	GetDeviceCount            func(*int32) status
	DeviceGetName             func(*byte, int32, int32) status
	DriverGetVersion          func(*int32) status
	GetErrorString            func(status) string
	StreamCreateWithFlags     func(*handle, uint32) status
	StreamBeginCapture        func(handle, int32) status
	StreamEndCapture          func(handle, *handle) status
	GraphInstantiateWithFlags func(*handle, handle, uint64) status
	GraphDestroy              func(handle) status
	GraphLaunch               func(handle, handle) status
	GraphExecDestroy          func(handle) status
	ModuleGetGlobal           func(*uint64, *uintptr, handle, string) status
	StreamSynchronize         func(handle) status
	StreamDestroy             func(handle) status
	ModuleLoadData            func(*handle, *byte) status
	ModuleUnload              func(handle) status
	ModuleGetFunction         func(*handle, handle, string) status
	ModuleLaunchKernel        func(handle, uint32, uint32, uint32, uint32, uint32, uint32, uint32, handle, *unsafe.Pointer, *unsafe.Pointer) status
	Malloc                    func(*uint64, uintptr) status
	Free                      func(uint64) status
	MemcpyHtoD                func(uint64, *byte, uintptr) status
	HostMalloc                func(**exchange, uintptr, uint32) status
	HostFree                  func(*exchange) status
	HostGetDevicePointer      func(*uint64, *exchange, uint32) status
	MemcpyHtoDAsync           func(uint64, *control, uintptr, handle) status
	MemcpyDtoH                func(*float32, uint64, uintptr) status
}

type rtcAPI struct {
	CreateProgram     func(*handle, string, string, int32, **byte, **byte) status
	CompileProgram    func(handle, int32, **byte) status
	GetProgramLogSize func(handle, *uintptr) status
	GetProgramLog     func(handle, *byte) status
	GetCodeSize       func(handle, *uintptr) status
	GetCode           func(handle, *byte) status
	DestroyProgram    func(*handle) status
	GetErrorString    func(status) string
}

func bind(library, prefix string, api any) error {
	lib, err := purego.Dlopen(library, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return err
	}
	fields := reflect.ValueOf(api).Elem()
	for i := range fields.NumField() {
		sym, err := purego.Dlsym(lib, prefix+fields.Type().Field(i).Name)
		if err != nil {
			purego.Dlclose(lib)
			return err
		}
		purego.RegisterFunc(fields.Field(i).Addr().Interface(), sym)
	}
	return nil
}

// HIP maintains process-wide state and worker threads. Keep both libraries
// loaded for the lifetime of the process, independently of individual engines.
var loadHIP = sync.OnceValues(func() (*hipAPI, error) {
	a := new(hipAPI)
	return a, bind("libamdhip64.so", "hip", a)
})

func (a *hipAPI) check(op string, rc status) error {
	if rc != 0 {
		return fmt.Errorf("HIP %s: %s", op, a.GetErrorString(rc))
	}
	return nil
}

//go:embed kernels.hip
var kernels string

// Exactly one visible device means HIPRTC's default target matches every
// engine. Reuse the code, but give each engine its own module and stream.
var compile = sync.OnceValues(func() ([]byte, error) {
	var rtc rtcAPI
	if err := bind("libhiprtc.so", "hiprtc", &rtc); err != nil {
		return nil, err
	}
	var program handle
	if rc := rtc.CreateProgram(&program, resident.HIPSource+kernels, "kernels.hip", 0, nil, nil); rc != 0 {
		return nil, fmt.Errorf("HIPRTC create program: %s", rtc.GetErrorString(rc))
	}
	defer rtc.DestroyProgram(&program)
	var size uintptr
	if rc := rtc.CompileProgram(program, 0, nil); rc != 0 {
		var log []byte
		if rtc.GetProgramLogSize(program, &size) == 0 && size > 0 {
			log = make([]byte, size)
			rtc.GetProgramLog(program, &log[0])
		}
		return nil, fmt.Errorf("HIPRTC compile: %s: %s", rtc.GetErrorString(rc), bytes.TrimRight(log, "\x00"))
	}
	if rc := rtc.GetCodeSize(program, &size); rc != 0 || size == 0 {
		return nil, fmt.Errorf("HIPRTC code size: %s", rtc.GetErrorString(rc))
	}
	code := make([]byte, size)
	if rc := rtc.GetCode(program, &code[0]); rc != 0 {
		return nil, fmt.Errorf("HIPRTC get code: %s", rtc.GetErrorString(rc))
	}
	return code, nil
})
