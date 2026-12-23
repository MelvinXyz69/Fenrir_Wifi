//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	wlanDLL                = syscall.NewLazyDLL("wlanapi.dll")
	procWlanOpenHandle     = wlanDLL.NewProc("WlanOpenHandle")
	procWlanCloseHandle    = wlanDLL.NewProc("WlanCloseHandle")
	procWlanEnumInterfaces = wlanDLL.NewProc("WlanEnumInterfaces")
	procWlanScan           = wlanDLL.NewProc("WlanScan")
	procWlanFreeMemory     = wlanDLL.NewProc("WlanFreeMemory")
)

type wlanInterfaceInfo struct {
	InterfaceGUID        [16]byte
	InterfaceDescription [256]uint16
	IsState              uint32
}

type wlanInterfaceInfoList struct {
	NumberOfItems uint32
	Index         uint32
	InterfaceInfo [1]wlanInterfaceInfo
}

// TriggerWLANScan asks the Windows WLAN service to scan for nearby networks
// now, then waits so the fresh results are ready for "netsh wlan show
// networks". It returns true when at least one scan request was accepted.
func TriggerWLANScan(wait time.Duration) bool {
	var negotiated uint32
	var handle uintptr
	// WLAN_CLIENT_VERSION_LONGHORN = 2
	r, _, _ := procWlanOpenHandle.Call(2, 0, uintptr(unsafe.Pointer(&negotiated)), uintptr(unsafe.Pointer(&handle)))
	if r != 0 || handle == 0 {
		return false
	}
	defer procWlanCloseHandle.Call(handle)

	var listPtr uintptr
	r, _, _ = procWlanEnumInterfaces.Call(handle, 0, uintptr(unsafe.Pointer(&listPtr)))
	if r != 0 || listPtr == 0 {
		return false
	}
	defer procWlanFreeMemory.Call(listPtr)

	list := (*wlanInterfaceInfoList)(uintptrToPointer(listPtr))
	accepted := false
	infoSize := unsafe.Sizeof(wlanInterfaceInfo{})
	for i := uint32(0); i < list.NumberOfItems; i++ {
		info := (*wlanInterfaceInfo)(unsafe.Add(unsafe.Pointer(&list.InterfaceInfo[0]), uintptr(i)*infoSize))
		r, _, _ = procWlanScan.Call(handle, uintptr(unsafe.Pointer(&info.InterfaceGUID)), 0, 0, 0)
		if r == 0 {
			accepted = true
		}
	}
	if accepted && wait > 0 {
		time.Sleep(wait)
	}
	return accepted
}

// uintptrToPointer turns an address returned by a Windows API call into an
// unsafe.Pointer through a pointer-sized container.
func uintptrToPointer(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}
