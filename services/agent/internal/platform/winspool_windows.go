//go:build windows

package platform

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	jobControlCancel            = 3
	jobStatusPaused             = 0x00000001
	jobStatusError              = 0x00000002
	jobStatusDeleting           = 0x00000004
	jobStatusSpooling           = 0x00000008
	jobStatusPrinting           = 0x00000010
	jobStatusOffline            = 0x00000020
	jobStatusPaperOut           = 0x00000040
	jobStatusPrinted            = 0x00000080
	jobStatusDeleted            = 0x00000100
	jobStatusBlockedDeviceQueue = 0x00000200
	jobStatusUserIntervention   = 0x00000400
	jobStatusComplete           = 0x00001000
)

var (
	winspoolDLL      = windows.NewLazySystemDLL("winspool.drv")
	procOpenPrinterW = winspoolDLL.NewProc("OpenPrinterW")
	procClosePrinter = winspoolDLL.NewProc("ClosePrinter")
	procEnumJobsW    = winspoolDLL.NewProc("EnumJobsW")
	procGetJobW      = winspoolDLL.NewProc("GetJobW")
	procSetJobW      = winspoolDLL.NewProc("SetJobW")
)

type windowsSystemTime struct {
	Year, Month, DayOfWeek, Day, Hour, Minute, Second, Milliseconds uint16
}

type windowsJobInfo1 struct {
	JobID        uint32
	PrinterName  *uint16
	MachineName  *uint16
	UserName     *uint16
	Document     *uint16
	DataType     *uint16
	StatusText   *uint16
	Status       uint32
	Priority     uint32
	Position     uint32
	TotalPages   uint32
	PagesPrinted uint32
	Submitted    windowsSystemTime
}

func windowsSpoolerJobState(printerName string, jobID uint32) (JobState, error) {
	handle, err := openWindowsPrinter(printerName)
	if err != nil {
		return JobState{}, err
	}
	defer closeWindowsPrinter(handle)
	info, exists, err := getWindowsJob(handle, jobID)
	if err != nil {
		return JobState{}, err
	}
	if !exists {
		return JobState{Status: "completed"}, nil
	}
	if info.Status&(jobStatusPrinted|jobStatusDeleted|jobStatusComplete) != 0 {
		return JobState{Status: "completed"}, nil
	}
	if message := windowsJobFailure(info); message != "" {
		return JobState{Status: "stopped", Active: true, ErrorMessage: message}, nil
	}
	if info.Status&jobStatusPrinting != 0 {
		return JobState{Status: "printing", Active: true}, nil
	}
	return JobState{Status: "queued", Active: true}, nil
}

func windowsSpoolerJobIDs(printerName string) (map[uint32]bool, error) {
	handle, err := openWindowsPrinter(printerName)
	if err != nil {
		return nil, err
	}
	defer closeWindowsPrinter(handle)

	var needed uint32
	var returned uint32
	result, _, callErr := procEnumJobsW.Call(
		uintptr(handle), 0, uintptr(^uint32(0)), 1, 0, 0,
		uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&returned)),
	)
	if result == 0 && needed == 0 && !errors.Is(callErr, windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, fmt.Errorf("EnumJobsW size query failed: %w", normalizeWindowsCallError(callErr))
	}
	jobs := make(map[uint32]bool)
	if needed == 0 {
		return jobs, nil
	}
	buffer := make([]byte, needed)
	result, _, callErr = procEnumJobsW.Call(
		uintptr(handle), 0, uintptr(^uint32(0)), 1,
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(needed),
		uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&returned)),
	)
	if result == 0 {
		return nil, fmt.Errorf("EnumJobsW failed: %w", normalizeWindowsCallError(callErr))
	}
	itemSize := unsafe.Sizeof(windowsJobInfo1{})
	for index := uint32(0); index < returned; index++ {
		offset := uintptr(index) * itemSize
		if offset+itemSize > uintptr(len(buffer)) {
			return nil, errors.New("EnumJobsW returned an invalid job buffer")
		}
		info := (*windowsJobInfo1)(unsafe.Pointer(&buffer[offset]))
		if info.JobID > 0 {
			jobs[info.JobID] = true
		}
	}
	return jobs, nil
}

func cancelWindowsSpoolerJob(printerName string, jobID uint32) error {
	handle, err := openWindowsPrinter(printerName)
	if err != nil {
		return err
	}
	defer closeWindowsPrinter(handle)
	_, exists, err := getWindowsJob(handle, jobID)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	result, _, callErr := procSetJobW.Call(uintptr(handle), uintptr(jobID), 0, 0, jobControlCancel)
	if result == 0 {
		if isMissingWindowsJobError(callErr) {
			return nil
		}
		return fmt.Errorf("SetJobW cancel failed: %w", normalizeWindowsCallError(callErr))
	}
	return nil
}

func openWindowsPrinter(printerName string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(printerName)
	if err != nil {
		return 0, err
	}
	var handle windows.Handle
	result, _, callErr := procOpenPrinterW.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&handle)), 0)
	if result == 0 {
		return 0, fmt.Errorf("OpenPrinterW failed: %w", normalizeWindowsCallError(callErr))
	}
	return handle, nil
}

func closeWindowsPrinter(handle windows.Handle) {
	if handle != 0 {
		procClosePrinter.Call(uintptr(handle))
	}
}

func getWindowsJob(handle windows.Handle, jobID uint32) (*windowsJobInfo1, bool, error) {
	var needed uint32
	result, _, callErr := procGetJobW.Call(uintptr(handle), uintptr(jobID), 1, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if result == 0 && isMissingWindowsJobError(callErr) {
		return nil, false, nil
	}
	if needed == 0 {
		return nil, false, fmt.Errorf("GetJobW size query failed: %w", normalizeWindowsCallError(callErr))
	}
	buffer := make([]byte, needed)
	result, _, callErr = procGetJobW.Call(uintptr(handle), uintptr(jobID), 1, uintptr(unsafe.Pointer(&buffer[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if result == 0 {
		if isMissingWindowsJobError(callErr) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("GetJobW failed: %w", normalizeWindowsCallError(callErr))
	}
	info := *(*windowsJobInfo1)(unsafe.Pointer(&buffer[0]))
	return &info, true, nil
}

func windowsJobFailure(info *windowsJobInfo1) string {
	switch {
	case info.Status&jobStatusOffline != 0:
		return "printer is offline"
	case info.Status&jobStatusPaperOut != 0:
		return "printer is out of paper"
	case info.Status&jobStatusUserIntervention != 0:
		return "printer requires user intervention"
	case info.Status&jobStatusBlockedDeviceQueue != 0:
		return "printer queue is blocked"
	case info.Status&jobStatusPaused != 0:
		return "printer queue is paused"
	case info.Status&jobStatusError != 0:
		return "Windows print spooler reported an error"
	case info.Status&jobStatusDeleting != 0:
		return "Windows is cancelling the print job"
	case info.Status&jobStatusSpooling != 0:
		return ""
	default:
		return ""
	}
}

func isMissingWindowsJobError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == windows.ERROR_FILE_NOT_FOUND || errno == windows.ERROR_INVALID_PARAMETER
}

func normalizeWindowsCallError(err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		return errors.New("unknown Windows spooler error")
	}
	return err
}
