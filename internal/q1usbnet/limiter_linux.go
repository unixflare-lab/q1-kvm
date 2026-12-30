package q1usbnet

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// limiter drops frames of the computer above a rate before the kernel spends
// time on them. The kernel of the Q1 has no traffic shaper, so this is an XDP
// program with a token bucket, which both directions share. TCP slows down to
// the rate. Frames for the Q1 itself are not counted.
type limiter struct {
	rate, state int // BPF maps
	lan, usb    int // BPF programs
}

const (
	rateShift = 20       // the rate is in bytes per nanosecond << rateShift
	burst     = 32 << 10 // bytes
	maxDebt   = 64 << 10 // a merged frame can have 64 KiB, so it may overdraw
	smallSize = 128      // acknowledgments, DNS and DHCP always pass
	maxIdleNs = 50e6     // more idle time does not add tokens
)

// Offsets in the value of the state map.
const (
	offTokens  = 0
	offLast    = 8
	offPassed  = 16
	offDropped = 24
	stateSize  = 32
)

func newLimiter(computer net.HardwareAddr) (l *limiter, err error) {
	if len(computer) != 6 {
		return nil, fmt.Errorf("invalid address of the computer: %s", computer)
	}
	// Without the compiler the program runs in the slow interpreter.
	_ = os.WriteFile("/proc/sys/net/core/bpf_jit_enable", []byte("1"), 0o644)
	l = &limiter{rate: -1, state: -1, lan: -1, usb: -1}
	defer func() {
		if err != nil {
			l.close()
			l = nil
		}
	}()
	if l.rate, err = newArray(8); err != nil {
		return l, fmt.Errorf("create the rate map: %w", err)
	}
	if l.state, err = newArray(stateSize); err != nil {
		return l, fmt.Errorf("create the state map: %w", err)
	}
	if l.lan, err = loadXDP(limiterProgram(computer, l.rate, l.state)); err != nil {
		return l, fmt.Errorf("load the limiter for Ethernet: %w", err)
	}
	if l.usb, err = loadXDP(limiterProgram(nil, l.rate, l.state)); err != nil {
		return l, fmt.Errorf("load the limiter for USB: %w", err)
	}
	return l, nil
}

func (l *limiter) close() {
	for _, fd := range []int{l.rate, l.state, l.lan, l.usb} {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}
}

// attach replaces the program of an earlier start.
func (l *limiter) attach(link netlink.Link, program int) error {
	if err := netlink.LinkSetXdpFdWithFlags(link, program, unix.XDP_FLAGS_SKB_MODE); err != nil {
		return fmt.Errorf("attach the limiter to %s: %w", link.Attrs().Name, err)
	}
	return nil
}

// setRate limits the computer to a number of bits per second.
func (l *limiter) setRate(bits float64) error {
	value := make([]byte, 8)
	binary.NativeEndian.PutUint64(value, uint64(bits/8/1e9*(1<<rateShift)))
	return mapElement(unix.BPF_MAP_UPDATE_ELEM, l.rate, value)
}

// counters returns the bytes the limiter passed and the frames it dropped.
func (l *limiter) counters() (passed, dropped uint64, err error) {
	value := make([]byte, stateSize)
	err = mapElement(unix.BPF_MAP_LOOKUP_ELEM, l.state, value)
	return binary.NativeEndian.Uint64(value[offPassed:]), binary.NativeEndian.Uint64(value[offDropped:]), err
}

func bpf(command int, attr unsafe.Pointer, size uintptr) (int, error) {
	fd, _, errno := unix.Syscall(unix.SYS_BPF, uintptr(command), uintptr(attr), size)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func newArray(valueSize uint32) (int, error) {
	attr := struct{ kind, key, value, entries uint32 }{unix.BPF_MAP_TYPE_ARRAY, 4, valueSize, 1}
	return bpf(unix.BPF_MAP_CREATE, unsafe.Pointer(&attr), unsafe.Sizeof(attr))
}

func mapElement(command, fd int, value []byte) error {
	var key uint32
	attr := struct {
		fd, _      uint32
		key, value uint64
		flags      uint64
	}{fd: uint32(fd), key: address(&key), value: address(&value[0])}
	_, err := bpf(command, unsafe.Pointer(&attr), unsafe.Sizeof(attr))
	runtime.KeepAlive(&key)
	runtime.KeepAlive(value)
	return err
}

func address[T any](p *T) uint64 { return uint64(uintptr(unsafe.Pointer(p))) }

func loadXDP(program []instruction) (int, error) {
	license := []byte("GPL\x00")
	log := make([]byte, 64<<10)
	attr := struct {
		kind, count       uint32
		program, license  uint64
		logLevel, logSize uint32
		log               uint64
		version, flags    uint32
	}{
		kind: unix.BPF_PROG_TYPE_XDP, count: uint32(len(program)),
		program: address(&program[0]), license: address(&license[0]),
	}
	fd, err := bpf(unix.BPF_PROG_LOAD, unsafe.Pointer(&attr), unsafe.Sizeof(attr))
	if err != nil && !errors.Is(err, unix.ENOSYS) {
		// Again with the messages of the verifier.
		attr.logLevel, attr.logSize, attr.log = 1, uint32(len(log)), address(&log[0])
		if fd, err = bpf(unix.BPF_PROG_LOAD, unsafe.Pointer(&attr), unsafe.Sizeof(attr)); err != nil {
			text := strings.TrimSpace(strings.TrimRight(string(log), "\x00"))
			err = fmt.Errorf("%w: %s", err, text[max(0, len(text)-400):])
		}
	}
	runtime.KeepAlive(program)
	runtime.KeepAlive(license)
	runtime.KeepAlive(log)
	return fd, err
}

// instruction is struct bpf_insn on a little-endian machine.
type instruction struct {
	code      uint8
	registers uint8 // source << 4 | destination
	offset    int16
	immediate int32
}

const (
	loadWord   = unix.BPF_LDX | unix.BPF_MEM | unix.BPF_W
	loadHalf   = unix.BPF_LDX | unix.BPF_MEM | unix.BPF_H
	loadDouble = unix.BPF_LDX | unix.BPF_MEM | unix.BPF_DW
	store      = unix.BPF_STX | unix.BPF_MEM | unix.BPF_DW
	storeZero  = unix.BPF_ST | unix.BPF_MEM | unix.BPF_W
	alu        = unix.BPF_ALU64
	jump       = unix.BPF_JMP

	xdpDrop, xdpPass            = 1, 2
	helperLookup, helperTimeNow = 1, 5
)

type assembler struct {
	code   []instruction
	labels map[string]int
	jumps  map[int]string
}

func (a *assembler) add(code int, dst, src uint8, offset int16, immediate int32) {
	a.code = append(a.code, instruction{uint8(code), src<<4 | dst, offset, immediate})
}

func (a *assembler) jump(code int, dst, src uint8, immediate int32, label string) {
	a.jumps[len(a.code)] = label
	a.add(jump|code, dst, src, 0, immediate)
}
func (a *assembler) label(name string) { a.labels[name] = len(a.code) }

func (a *assembler) finish() []instruction {
	for at, label := range a.jumps {
		a.code[at].offset = int16(a.labels[label] - at - 1)
	}
	return a.code
}

// lookup leaves the address of the only element of a map in r0.
func (a *assembler) lookup(fd int) {
	a.add(storeZero, 10, 0, -4, 0)
	a.add(unix.BPF_LD|unix.BPF_IMM|unix.BPF_DW, 1, unix.BPF_PSEUDO_MAP_FD, 0, int32(fd))
	a.add(0, 0, 0, 0, 0)
	a.add(alu|unix.BPF_MOV|unix.BPF_X, 2, 10, 0, 0)
	a.add(alu|unix.BPF_ADD|unix.BPF_K, 2, 0, 0, -4)
	a.add(jump|unix.BPF_CALL, 0, 0, 0, helperLookup)
	a.jump(unix.BPF_JEQ|unix.BPF_K, 0, 0, 0, "pass")
}

// limiterProgram limits the frames to a destination, or all frames if it is nil.
func limiterProgram(destination net.HardwareAddr, rate, state int) []instruction {
	a := &assembler{labels: map[string]int{}, jumps: map[int]string{}}
	a.add(loadWord, 6, 1, 0, 0) // r6 = start of the frame
	a.add(loadWord, 7, 1, 4, 0) // r7 = end of the frame
	if destination != nil {
		a.add(alu|unix.BPF_MOV|unix.BPF_X, 2, 6, 0, 0)
		a.add(alu|unix.BPF_ADD|unix.BPF_K, 2, 0, 0, 14)
		a.jump(unix.BPF_JGT|unix.BPF_X, 2, 7, 0, "pass")
		for i := 0; i < 6; i += 2 {
			a.add(loadHalf, 3, 6, int16(i), 0)
			a.jump(unix.BPF_JNE|unix.BPF_K, 3, 0, int32(binary.NativeEndian.Uint16(destination[i:])), "pass")
		}
	}
	a.add(alu|unix.BPF_MOV|unix.BPF_X, 8, 7, 0, 0)
	a.add(alu|unix.BPF_SUB|unix.BPF_X, 8, 6, 0, 0) // r8 = length
	a.lookup(rate)
	a.add(loadDouble, 9, 0, 0, 0)                    // r9 = rate
	a.jump(unix.BPF_JEQ|unix.BPF_K, 9, 0, 0, "pass") // no limit yet
	a.lookup(state)
	a.add(alu|unix.BPF_MOV|unix.BPF_X, 7, 0, 0, 0) // r7 = state

	a.add(jump|unix.BPF_CALL, 0, 0, 0, helperTimeNow)
	a.add(loadDouble, 1, 7, offLast, 0)
	a.add(store, 7, 0, offLast, 0)
	a.add(alu|unix.BPF_SUB|unix.BPF_X, 0, 1, 0, 0) // r0 = time since the last frame
	a.jump(unix.BPF_JLE|unix.BPF_K, 0, 0, maxIdleNs, "elapsed")
	a.add(alu|unix.BPF_MOV|unix.BPF_K, 0, 0, 0, maxIdleNs)
	a.label("elapsed")
	a.add(alu|unix.BPF_MUL|unix.BPF_X, 0, 9, 0, 0)
	a.add(alu|unix.BPF_RSH|unix.BPF_K, 0, 0, 0, rateShift)
	a.add(loadDouble, 2, 7, offTokens, 0) // r2 = tokens, negative in debt
	a.add(alu|unix.BPF_ADD|unix.BPF_X, 2, 0, 0, 0)
	a.jump(unix.BPF_JSLE|unix.BPF_K, 2, 0, burst, "filled")
	a.add(alu|unix.BPF_MOV|unix.BPF_K, 2, 0, 0, burst)
	a.label("filled")

	a.jump(unix.BPF_JLE|unix.BPF_K, 8, 0, smallSize, "take")
	a.jump(unix.BPF_JSGT|unix.BPF_K, 2, 0, 0, "take")
	a.add(store, 7, 2, offTokens, 0)
	a.add(loadDouble, 1, 7, offDropped, 0)
	a.add(alu|unix.BPF_ADD|unix.BPF_K, 1, 0, 0, 1)
	a.add(store, 7, 1, offDropped, 0)
	a.add(alu|unix.BPF_MOV|unix.BPF_K, 0, 0, 0, xdpDrop)
	a.add(jump|unix.BPF_EXIT, 0, 0, 0, 0)

	a.label("take")
	a.add(alu|unix.BPF_SUB|unix.BPF_X, 2, 8, 0, 0)
	a.jump(unix.BPF_JSGE|unix.BPF_K, 2, 0, -maxDebt, "paid")
	a.add(alu|unix.BPF_MOV|unix.BPF_K, 2, 0, 0, -maxDebt)
	a.label("paid")
	a.add(store, 7, 2, offTokens, 0)
	a.add(loadDouble, 1, 7, offPassed, 0)
	a.add(alu|unix.BPF_ADD|unix.BPF_X, 1, 8, 0, 0)
	a.add(store, 7, 1, offPassed, 0)
	a.label("pass")
	a.add(alu|unix.BPF_MOV|unix.BPF_K, 0, 0, 0, xdpPass)
	a.add(jump|unix.BPF_EXIT, 0, 0, 0, 0)
	return a.finish()
}
