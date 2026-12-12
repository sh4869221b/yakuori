//go:build gpu && linux && amd64

// Package vulkan runs the translation decoder on a discrete AMD Vulkan device.
package vulkan

import (
	"fmt"
	"reflect"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Only core compute calls are needed. These are the Linux/amd64 Vulkan 1.2
// ABI layouts (Vk* in vulkan_core.h). The loader supplies device dispatch.
// There is no window system, C compiler or graphics context on this path.
type handle uintptr
type pointer = unsafe.Pointer
type result int32

func (r result) check(op string) error {
	if r != 0 {
		return fmt.Errorf("Vulkan %s: VkResult %d", op, r)
	}
	return nil
}

type api struct {
	CreateInstance                         func(*instanceInfo, pointer, *handle) result
	DestroyInstance                        func(handle, pointer)
	EnumeratePhysicalDevices               func(handle, *uint32, *handle) result
	GetPhysicalDeviceProperties2           func(handle, *properties)
	GetPhysicalDeviceMemoryProperties2     func(handle, *memoryProperties)
	GetPhysicalDeviceQueueFamilyProperties func(handle, *uint32, *queueFamily)
	CreateDevice                           func(handle, *deviceInfo, pointer, *handle) result
	DestroyDevice                          func(handle, pointer)
	GetDeviceQueue                         func(handle, uint32, uint32, *handle)
	CreateBuffer                           func(handle, *bufferInfo, pointer, *handle) result
	DestroyBuffer                          func(handle, handle, pointer)
	GetBufferMemoryRequirements            func(handle, handle, *memoryRequirements)
	AllocateMemory                         func(handle, *allocationInfo, pointer, *handle) result
	FreeMemory                             func(handle, handle, pointer)
	BindBufferMemory                       func(handle, handle, handle, uint64) result
	MapMemory                              func(handle, handle, uint64, uint64, uint32, *pointer) result
	UnmapMemory                            func(handle, handle)
	GetBufferDeviceAddress                 func(handle, *addressInfo) uint64
	CreateShaderModule                     func(handle, *shaderInfo, pointer, *handle) result
	DestroyShaderModule                    func(handle, handle, pointer)
	CreatePipelineLayout                   func(handle, *layoutInfo, pointer, *handle) result
	DestroyPipelineLayout                  func(handle, handle, pointer)
	CreateComputePipelines                 func(handle, handle, uint32, *pipelineInfo, pointer, *handle) result
	DestroyPipeline                        func(handle, handle, pointer)
	CreateCommandPool                      func(handle, *poolInfo, pointer, *handle) result
	DestroyCommandPool                     func(handle, handle, pointer)
	AllocateCommandBuffers                 func(handle, *commandInfo, *handle) result
	FreeCommandBuffers                     func(handle, handle, uint32, *handle)
	BeginCommandBuffer                     func(handle, *beginInfo) result
	EndCommandBuffer                       func(handle) result
	CmdBindPipeline                        func(handle, uint32, handle)
	CmdPushConstants                       func(handle, handle, uint32, uint32, uint32, *push)
	CmdDispatch                            func(handle, uint32, uint32, uint32)
	CmdPipelineBarrier                     func(handle, uint32, uint32, uint32, uint32, *memoryBarrier, uint32, pointer, uint32, pointer)
	QueueSubmit                            func(handle, uint32, *submitInfo, handle) result
	QueueWaitIdle                          func(handle) result
}

func (a *api) bind(lib uintptr) error {
	fields := reflect.ValueOf(a).Elem()
	for i := range fields.NumField() {
		sym, err := purego.Dlsym(lib, "vk"+fields.Type().Field(i).Name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(fields.Field(i).Addr().Interface(), sym)
	}
	return nil
}

type header struct {
	kind uint32
	next pointer
}
type applicationInfo struct {
	header
	name                      *byte
	version                   uint32
	engine                    *byte
	engineVersion, apiVersion uint32
}
type instanceInfo struct {
	header
	flags          uint32
	app            *applicationInfo
	layerCount     uint32
	layers         **byte
	extensionCount uint32
	extensions     **byte
}
type properties struct {
	header
	version, driver, vendor, id, kind uint32
	name                              [256]byte
	// Remaining VkPhysicalDeviceProperties (cache UUID, limits, sparse
	// properties) are opaque here. Retain space and 64-bit alignment.
	tail [80]uint64
}
type driverProperties struct {
	header
	id          uint32
	name, info  [256]byte
	conformance [4]byte
}
type subgroupProperties struct {
	header
	size, stages, operations, quad uint32
}
type memoryBudget struct {
	header
	budget, usage [16]uint64
}
type memoryProperties struct {
	header
	typeCount uint32
	types     [32]struct{ flags, heap uint32 }
	heapCount uint32
	heaps     [16]struct {
		size  uint64
		flags uint32
	}
}
type queueFamily struct {
	flags, count, timestampBits uint32
	granularity                 [3]uint32
}
type addressFeatures struct {
	header
	enabled, replay, multiDevice uint32
}
type queueInfo struct {
	header
	flags, family, count uint32
	priority             *float32
}
type deviceInfo struct {
	header
	flags, count   uint32
	queues         *queueInfo
	layerCount     uint32
	layers         **byte
	extensionCount uint32
	extensions     **byte
	features       pointer
}
type bufferInfo struct {
	header
	flags                    uint32
	size                     uint64
	usage, mode, familyCount uint32
	families                 *uint32
}
type memoryRequirements struct {
	size, alignment uint64
	types           uint32
}
type allocationFlags struct {
	header
	flags, mask uint32
}
type allocationInfo struct {
	header
	size  uint64
	index uint32
}
type addressInfo struct {
	header
	buffer handle
}
type shaderInfo struct {
	header
	flags uint32
	size  uintptr
	code  *byte
}
type pushRange struct{ stage, offset, size uint32 }
type layoutInfo struct {
	header
	flags, layoutCount uint32
	layouts            *handle
	rangeCount         uint32
	ranges             *pushRange
}
type specEntry struct {
	id, offset uint32
	size       uintptr
}
type specialization struct {
	count   uint32
	entries *specEntry
	size    uintptr
	data    *pipelineKey
}
type stageInfo struct {
	header
	flags, stage uint32
	module       handle
	name         *byte
	spec         *specialization
}
type pipelineInfo struct {
	header
	flags        uint32
	stage        stageInfo
	layout, base handle
	baseIndex    int32
}
type poolInfo struct {
	header
	flags, family uint32
}
type commandInfo struct {
	header
	pool         handle
	level, count uint32
}
type beginInfo struct {
	header
	flags       uint32
	inheritance pointer
}
type memoryBarrier struct {
	header
	src, dst uint32
}
type submitInfo struct {
	header
	waitCount   uint32
	waits       *handle
	waitStages  *uint32
	count       uint32
	commands    *handle
	signalCount uint32
	signals     *handle
}
