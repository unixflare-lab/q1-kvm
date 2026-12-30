package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The case LED uses three active-low GPIOs, which the running system has exported.
const (
	ledRed   = 1 << iota // GPIO 66
	ledGreen             // GPIO 67
	ledBlue              // GPIO 68
)

const (
	handoffLEDPeriod = 500 * time.Millisecond
	ledModeFile      = "/run/q1-led-mode"
)

// handoffLED shows the update on the case LED. It alternates green and blue while the
// software volume is written, like the stock firmware, and blinks red after a failure.
// Every method accepts a nil receiver, so an update never depends on the LED.
type handoffLED struct {
	pins   [3]*os.File
	mu     sync.Mutex
	frames [2]int
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
}

// startHandoffLED returns nil when the LED is unavailable or switched off by the user.
func startHandoffLED(sysRoot, modeFile string, period time.Duration) *handoffLED {
	if mode, err := os.ReadFile(modeFile); err == nil && strings.TrimSpace(string(mode)) == "off" {
		return nil
	}
	l := &handoffLED{frames: [2]int{ledGreen, ledBlue}, stop: make(chan struct{}), done: make(chan struct{})}
	for i, name := range []string{"gpio66", "gpio67", "gpio68"} {
		// Keep the files open: sysfs moves to another mount point during the pivot.
		f, err := os.OpenFile(filepath.Join(sysRoot, "class/gpio", name, "value"), os.O_WRONLY, 0)
		if err != nil {
			l.closePins()
			return nil
		}
		l.pins[i] = f
	}
	go func() {
		defer close(l.done)
		tick := time.NewTicker(period)
		defer tick.Stop()
		for frame := 0; ; frame ^= 1 {
			l.mu.Lock()
			colors := l.frames[frame]
			l.mu.Unlock()
			l.show(colors)
			select {
			case <-l.stop:
				return
			case <-tick.C:
			}
		}
	}()
	return l
}

func (l *handoffLED) show(colors int) {
	for i, pin := range l.pins {
		level := []byte("1")
		if colors&(1<<i) != 0 {
			level = []byte("0")
		}
		_, _ = pin.WriteAt(level, 0)
	}
}

func (l *handoffLED) closePins() {
	for _, pin := range l.pins {
		if pin != nil {
			pin.Close()
		}
	}
}

// fail switches to blinking red.
func (l *handoffLED) fail() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.frames = [2]int{ledRed, 0}
	l.mu.Unlock()
}

// finish stops the blinking and leaves the last color on until the reboot.
func (l *handoffLED) finish() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		close(l.stop)
		<-l.done
		l.closePins()
	})
}
