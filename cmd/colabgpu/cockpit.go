// cockpit.go renders the non-clobbering TTY GPU/VRAM/utilization/CU status line for exec runs.
package main

import (
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type cockpitWriter struct {
	mu     sync.Mutex
	w      io.Writer
	tty    bool
	rate   float64
	active bool
}

func newCockpitWriter(w io.Writer, burnRate float64) *cockpitWriter {
	f, ok := w.(*os.File)
	tty := false
	if ok {
		if fi, err := f.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			tty = true
		}
	}
	return &cockpitWriter{w: w, tty: tty, rate: burnRate}
}

func (c *cockpitWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active {
		_, _ = io.WriteString(c.w, "\r\x1b[2K")
		c.active = false
	}
	return c.w.Write(p)
}

func (c *cockpitWriter) UpdateGPU(g colab.GPUStat) {
	if !c.tty {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	line := fmt.Sprintf("\r\x1b[2K  \x1b[36m[%s · VRAM %.1f/%.1fGB · Util %d%%",
		g.Name, float64(g.VRAMUsedMB)/1024, float64(g.VRAMTotalMB)/1024, g.Util)
	if c.rate > 0 {
		line += fmt.Sprintf(" · %.1f CU/hr", c.rate)
	}
	_, _ = io.WriteString(c.w, line+"]\x1b[0m")
	c.active = true
}

func (c *cockpitWriter) Clear() {
	if !c.tty {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active {
		_, _ = io.WriteString(c.w, "\r\x1b[2K")
		c.active = false
	}
}

type clearWriter struct {
	c *cockpitWriter
	w io.Writer
}

func (cw clearWriter) Write(p []byte) (int, error) {
	cw.c.Clear()
	return cw.w.Write(p)
}

func (c *cockpitWriter) Wrap(w io.Writer) io.Writer {
	if !c.tty {
		return w
	}
	return clearWriter{c: c, w: w}
}
