//go:build windows

package proc

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	pollEvery = 10 * time.Millisecond
	killWait  = 5 * time.Second

	processQueryLimited = 0x1000
	waitObject0         = 0
	processSetQuota     = 0x0100
	processTerminate    = 0x0001
	processSynchronize  = 0x100000
	threadSuspendResume = 0x0002

	jobQuery     = 0x0004
	jobTerminate = 0x0008

	jobInfoBasicAccounting = 1
	jobInfoCompletionPort  = 7
	jobInfoExtendedLimit   = 9

	jobLimitKillOnClose = 0x2000
	jobMsgActiveZero    = 4

	createSuspended  = 0x00000004
	th32csSnapThread = 0x00000004

	errorFileNotFound  = 2
	errorInvalidParam  = 87
	errorAlreadyExists = 183
)

var (
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessName    = kernel32.NewProc("QueryFullProcessImageNameW")
	procCreateJobObject         = kernel32.NewProc("CreateJobObjectW")
	procOpenJobObject           = kernel32.NewProc("OpenJobObjectW")
	procAssignProcessToJob      = kernel32.NewProc("AssignProcessToJobObject")
	procSetInformationJobObject = kernel32.NewProc("SetInformationJobObject")
	procQueryInformationJob     = kernel32.NewProc("QueryInformationJobObject")
	procTerminateJobObject      = kernel32.NewProc("TerminateJobObject")
	procIsProcessInJob          = kernel32.NewProc("IsProcessInJob")
	procOpenThread              = kernel32.NewProc("OpenThread")
	procResumeThread            = kernel32.NewProc("ResumeThread")
	procThread32First           = kernel32.NewProc("Thread32First")
	procThread32Next            = kernel32.NewProc("Thread32Next")
	procCreateIoCompletionPort  = kernel32.NewProc("CreateIoCompletionPort")
	procGetQueuedStatus         = kernel32.NewProc("GetQueuedCompletionStatus")
)

// Read gives Start as the creation time in 100 ns ticks and Cmdline as the full image path. It
// reads no arguments: that takes an undocumented call, and the creation time alone tells a
// reused pid apart.
func Read(pid int) (Identity, error) {
	h, err := syscall.OpenProcess(processQueryLimited|processSynchronize, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.Errno(errorInvalidParam)) {
			return Identity{}, ErrGone
		}
		return Identity{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer syscall.CloseHandle(h)
	// A process that has exited keeps its pid while a handle is open; it is signalled.
	if ev, err := syscall.WaitForSingleObject(h, 0); err != nil {
		return Identity{}, fmt.Errorf("read process %d: %w", pid, err)
	} else if ev == waitObject0 {
		return Identity{}, ErrGone
	}
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return Identity{}, fmt.Errorf("read the times of process %d: %w", pid, err)
	}
	buf := make([]uint16, syscall.MAX_LONG_PATH)
	size := uint32(len(buf))
	if r, _, e := procQueryFullProcessName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return Identity{}, fmt.Errorf("read the image of process %d: %w", pid, e)
	}
	ticks := uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
	return Identity{Start: strconv.FormatUint(ticks, 10), Cmdline: syscall.UTF16ToString(buf[:size])}, nil
}

func jobName(pid int) *uint16 {
	p, _ := syscall.UTF16PtrFromString("op-harness-" + strconv.Itoa(pid))
	return p
}

// openJob opens op-harness-<pid>; found is false when no handle holds that job any more.
func openJob(pid int, access uint32) (h syscall.Handle, found bool, err error) {
	r, _, e := procOpenJobObject.Call(uintptr(access), 0, uintptr(unsafe.Pointer(jobName(pid))))
	if r == 0 {
		if errors.Is(e, syscall.Errno(errorFileNotFound)) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("open job op-harness-%d: %w", pid, e)
	}
	return syscall.Handle(r), true, nil
}

func activeProcesses(h syscall.Handle) (uint32, error) {
	var info struct {
		TotalUserTime, TotalKernelTime, ThisPeriodUser, ThisPeriodKernel int64
		PageFaults, TotalProcesses, ActiveProcesses, Terminated          uint32
	}
	r, _, e := procQueryInformationJob.Call(uintptr(h), jobInfoBasicAccounting, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
	if r == 0 {
		return 0, fmt.Errorf("query job: %w", e)
	}
	return info.ActiveProcesses, nil
}

// GroupGone is true when the job is gone or holds no process. A job that cannot be opened for
// another reason is not gone.
func GroupGone(pgid int) bool {
	h, found, err := openJob(pgid, jobQuery)
	if err != nil {
		return false
	}
	if !found {
		return true
	}
	defer syscall.CloseHandle(h)
	n, err := activeProcesses(h)
	return err == nil && n == 0
}

// GroupOf is pid while op-harness-<pid> holds the process. A missing pid is ErrGone. A live
// process that the job does not hold gives 0, which matches no recorded group.
func GroupOf(pid int) (int, error) {
	ph, err := syscall.OpenProcess(processQueryLimited, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.Errno(errorInvalidParam)) {
			return 0, ErrGone
		}
		return 0, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer syscall.CloseHandle(ph)
	jh, found, err := openJob(pid, jobQuery)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, nil
	}
	defer syscall.CloseHandle(jh)
	var in uint32
	if r, _, e := procIsProcessInJob.Call(uintptr(ph), uintptr(jh), uintptr(unsafe.Pointer(&in))); r == 0 {
		return 0, fmt.Errorf("check job membership of process %d: %w", pid, e)
	}
	if in == 0 {
		return 0, nil
	}
	return pid, nil
}

// OwnGroup is the node's pid: no job is named after it.
func OwnGroup() int { return syscall.Getpid() }

// EndGroup terminates the job and waits until it is empty for at most 5 seconds. Windows has no
// SIGTERM, so grace is not used. The caller has verified the group.
func EndGroup(ctx context.Context, pgid int, _ time.Duration) error {
	if pgid <= 1 {
		return fmt.Errorf("refuse to end job op-harness-%d", pgid)
	}
	h, found, err := openJob(pgid, jobQuery|jobTerminate)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if r, _, e := procTerminateJobObject.Call(uintptr(h), 1); r == 0 {
		syscall.CloseHandle(h)
		return fmt.Errorf("end job op-harness-%d: %w", pgid, e)
	}
	syscall.CloseHandle(h)
	deadline := time.NewTimer(killWait)
	defer deadline.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for !GroupGone(pgid) {
		select {
		case <-tick.C:
		case <-deadline.C:
			return fmt.Errorf("job op-harness-%d is not empty after it was ended", pgid)
		case <-ctx.Done():
			return fmt.Errorf("job op-harness-%d is not empty: %w", pgid, ctx.Err())
		}
	}
	return nil
}

// Job holds one harness and everything it starts. Closing the last handle ends them, so a node
// that dies takes its harnesses with it.
type Job struct {
	mu     sync.Mutex
	h      syscall.Handle // 0 once closed
	port   syscall.Handle
	empty  chan struct{}
	closed bool
	once   sync.Once
}

// StartInJob starts cmd suspended, assigns it to a new job op-harness-<pid> with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, then resumes it. No process of cmd runs outside the job.
func StartInJob(cmd *exec.Cmd) (*Job, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	j, err := AdoptSuspended(pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("start %s in a job: %w", cmd.Path, err)
	}
	return j, nil
}

// AdoptSuspended puts a process that was created suspended into a new job op-harness-<pid> with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, then resumes it. On an error the job is closed and the
// process is not resumed; the caller ends it.
func AdoptSuspended(pid int) (*Job, error) {
	j, err := newJob(pid)
	if err == nil {
		err = j.adopt(pid)
	}
	if err == nil {
		err = resumeProcess(pid)
	}
	if err != nil {
		if j != nil {
			j.Close()
		}
		return nil, err
	}
	return j, nil
}

func newJob(pid int) (*Job, error) {
	r, _, e := procCreateJobObject.Call(0, uintptr(unsafe.Pointer(jobName(pid))))
	if r == 0 {
		return nil, fmt.Errorf("create job op-harness-%d: %w", pid, e)
	}
	j := &Job{h: syscall.Handle(r), empty: make(chan struct{})}
	if errors.Is(e, syscall.Errno(errorAlreadyExists)) {
		j.Close()
		return nil, fmt.Errorf("job op-harness-%d exists already", pid)
	}
	var limits struct {
		PerProcessUserTimeLimit, PerJobUserTimeLimit int64
		LimitFlags                                   uint32
		MinWorkingSet, MaxWorkingSet                 uintptr
		ActiveProcessLimit                           uint32
		Affinity                                     uintptr
		PriorityClass, SchedulingClass               uint32
		IoCounts                                     [6]uint64
		ProcessMemoryLimit, JobMemoryLimit           uintptr
		PeakProcessMemory, PeakJobMemory             uintptr
	}
	limits.LimitFlags = jobLimitKillOnClose
	if err := j.setInfo(jobInfoExtendedLimit, unsafe.Pointer(&limits), unsafe.Sizeof(limits)); err != nil {
		j.Close()
		return nil, fmt.Errorf("set the limits of job op-harness-%d: %w", pid, err)
	}
	// INVALID_HANDLE_VALUE as the file handle makes a new port.
	pr, _, pe := procCreateIoCompletionPort.Call(^uintptr(0), 0, 0, 1)
	if pr == 0 {
		j.Close()
		return nil, fmt.Errorf("create the completion port of job op-harness-%d: %w", pid, pe)
	}
	port := syscall.Handle(pr)
	j.port = port
	assoc := struct {
		Key  uintptr
		Port syscall.Handle
	}{0, port}
	if err := j.setInfo(jobInfoCompletionPort, unsafe.Pointer(&assoc), unsafe.Sizeof(assoc)); err != nil {
		j.Close()
		return nil, fmt.Errorf("bind the completion port of job op-harness-%d: %w", pid, err)
	}
	go j.watch()
	return j, nil
}

// setInfo calls SetInformationJobObject on the job with one information class.
func (j *Job) setInfo(class uintptr, info unsafe.Pointer, size uintptr) error {
	if r, _, e := procSetInformationJobObject.Call(uintptr(j.h), class, uintptr(info), size); r == 0 {
		return e
	}
	return nil
}

// watch ends on the job's active-process-zero message once the job confirms it holds no
// process, or when the port closes.
func (j *Job) watch() {
	for {
		var n, key uintptr
		var ov uintptr
		r, _, _ := procGetQueuedStatus.Call(uintptr(j.port), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&ov)), uintptr(syscall.INFINITE))
		if r == 0 && ov == 0 {
			return
		}
		if n != jobMsgActiveZero {
			continue
		}
		j.mu.Lock()
		if j.closed {
			j.mu.Unlock()
			return
		}
		active, err := activeProcesses(j.h)
		j.mu.Unlock()
		if err == nil && active == 0 {
			j.signalEmpty()
			return
		}
	}
}

func (j *Job) signalEmpty() { j.once.Do(func() { close(j.empty) }) }

func (j *Job) adopt(pid int) error {
	ph, err := syscall.OpenProcess(processSetQuota|processTerminate|processSynchronize, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer syscall.CloseHandle(ph)
	if r, _, e := procAssignProcessToJob.Call(uintptr(j.h), uintptr(ph)); r == 0 {
		return fmt.Errorf("assign process %d to its job: %w", pid, e)
	}
	return nil
}

// resumeProcess resumes the threads of a process that was created suspended: it has one.
func resumeProcess(pid int) error {
	snap, err := syscall.CreateToolhelp32Snapshot(th32csSnapThread, 0)
	if err != nil {
		return fmt.Errorf("list the threads of process %d: %w", pid, err)
	}
	defer syscall.CloseHandle(snap)
	var e struct {
		Size, Usage, ThreadID, OwnerPID uint32
		BasePri, DeltaPri               int32
		Flags                           uint32
	}
	e.Size = uint32(unsafe.Sizeof(e))
	resumed := 0
	next := procThread32First
	for {
		r, _, _ := next.Call(uintptr(snap), uintptr(unsafe.Pointer(&e)))
		if r == 0 {
			break
		}
		next = procThread32Next
		if int(e.OwnerPID) != pid {
			continue
		}
		th, _, oe := procOpenThread.Call(threadSuspendResume, 0, uintptr(e.ThreadID))
		if th == 0 {
			return fmt.Errorf("open a thread of process %d: %w", pid, oe)
		}
		r, _, re := procResumeThread.Call(th)
		syscall.CloseHandle(syscall.Handle(th))
		if int32(r) == -1 {
			return fmt.Errorf("resume a thread of process %d: %w", pid, re)
		}
		resumed++
	}
	if resumed == 0 {
		return fmt.Errorf("process %d has no thread to resume", pid)
	}
	return nil
}

// Terminate ends every process in the job. Calling it on a closed job does nothing.
func (j *Job) Terminate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	if r, _, e := procTerminateJobObject.Call(uintptr(j.h), 1); r == 0 {
		return fmt.Errorf("end the job: %w", e)
	}
	return nil
}

// Empty is closed when the job reports no active process, or after Close.
func (j *Job) Empty() <-chan struct{} { return j.empty }

// Close releases the job. Any process still in it is ended (KILL_ON_JOB_CLOSE).
func (j *Job) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	err := syscall.CloseHandle(j.h)
	if j.port != 0 {
		_ = syscall.CloseHandle(j.port)
	}
	// Kill-on-close ends what the job held.
	j.signalEmpty()
	return err
}

// Gone reports whether the process has ended.
func Gone(pid int) bool {
	h, err := syscall.OpenProcess(processSynchronize|processQueryLimited, false, uint32(pid))
	if err != nil {
		// No such pid; any other error (access denied) means the process exists.
		return errors.Is(err, syscall.Errno(errorInvalidParam))
	}
	defer syscall.CloseHandle(h)
	ev, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && ev == syscall.WAIT_OBJECT_0
}

// KillTree ends the process pid started. Its own children die with their jobs.
func KillTree(pid int) {
	h, err := syscall.OpenProcess(processTerminate, false, uint32(pid))
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	_ = syscall.TerminateProcess(h, 1)
}

// Reap does nothing: Windows keeps no zombie.
func Reap(int) {}

// SessionOf has no answer here.
func SessionOf(string) (int, bool) { return 0, false }
