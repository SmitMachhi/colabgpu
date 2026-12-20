// cmd_forward.go parses --port mappings, starts loopback HTTP forwarders, and runs pure port-forward sessions.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type portMapping struct {
	Local  int `json:"local"`
	Remote int `json:"remote"`
}

func (p portMapping) String() string {
	if p.Local == p.Remote {
		return strconv.Itoa(p.Remote)
	}
	return fmt.Sprintf("%d:%d", p.Local, p.Remote)
}

type portList []portMapping

func (p *portList) String() string {
	parts := make([]string, len(*p))
	for i, m := range *p {
		parts[i] = m.String()
	}
	return strings.Join(parts, ",")
}

func (p *portList) Set(v string) error {
	added := 0
	for _, raw := range strings.Split(v, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		m, err := parsePortMapping(tok)
		if err != nil {
			return err
		}
		for _, prev := range *p {
			if prev.Local == m.Local {
				return fmt.Errorf("duplicate local --port %d", m.Local)
			}
		}
		*p = append(*p, m)
		added++
	}
	if added == 0 {
		return fmt.Errorf("invalid --port value %q", v)
	}
	return nil
}

func (p portList) firstRemote() int {
	if len(p) == 0 {
		return 0
	}
	return p[0].Remote
}

func (p portList) specs() []string {
	out := make([]string, len(p))
	for i, m := range p {
		out[i] = m.String()
	}
	return out
}

func parsePortMapping(tok string) (portMapping, error) {
	if lStr, rStr, ok := strings.Cut(tok, ":"); ok {
		l, err := parsePortNum(lStr)
		if err != nil {
			return portMapping{}, fmt.Errorf("invalid local port in %q: %w", tok, err)
		}
		r, err := parsePortNum(rStr)
		if err != nil {
			return portMapping{}, fmt.Errorf("invalid remote port in %q: %w", tok, err)
		}
		return portMapping{Local: l, Remote: r}, nil
	}
	n, err := parsePortNum(tok)
	if err != nil {
		return portMapping{}, fmt.Errorf("invalid --port %q: %w", tok, err)
	}
	return portMapping{Local: n, Remote: n}, nil
}

func parsePortNum(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("port must be 1..65535")
	}
	return n, nil
}

func startForwardProxies(ctx context.Context, cl *colab.Client, rt colab.Runtime, ports []portMapping, errOut io.Writer) ([]colab.ForwardInfo, context.CancelFunc, error) {
	pctx, cancel := context.WithCancel(ctx)
	infos := make([]colab.ForwardInfo, 0, len(ports))
	for _, m := range ports {
		info, err := colab.StartForwardProxy(pctx, cl, rt, m.Local, m.Remote)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		infos = append(infos, info)
		fmt.Fprintf(errOut, "  Forward :%d -> %s (HTTP loopback · upstream PQC TLS 1.3)\n", m.Remote, info.LocalURL)
	}
	return infos, cancel, nil
}

func executePortForwardOnly(ctx context.Context, o execJobOpts, errOut io.Writer) error {
	if o.forceNew {
		return errors.New("--new requires a command to run (omit --new to forward ports from an active runtime)")
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	runCtx, cancelRun := context.WithCancel(runCtx)
	defer cancelRun()
	cr, err := acquireComputeRuntime(runCtx, computeOpts{
		gpuMode: o.gpuMode, runtimeName: o.rtName, oauthPath: o.oauthPath, project: o.project,
		label: "forward", wait: o.wait, noAlloc: true, shareActive: true, gpuExplicit: o.gpuExplicit,
	}, errOut)
	if err != nil {
		return err
	}
	defer teardownCompute(cr, true, errOut)
	_, cancelFwd, err := startForwardProxies(runCtx, cr.cl, cr.rt, o.ports, errOut)
	if err != nil {
		return err
	}
	defer cancelFwd()
	defer colab.StartKeepAlive(runCtx, cr.cl, cr.rt, colab.DefaultKeepAliveInterval)()
	if o.maxCU > 0 {
		go watchMaxCU(runCtx, cr.cl, o.maxCU, cr.startCU, 60*time.Second, func(spent float64) {
			fmt.Fprintf(errOut, "\n  [colabgpu] budget guard reached (%.1f/%.1f CU) — stopping port forward\n", spent, o.maxCU)
			cancelRun()
		})
	}
	fmt.Fprintf(errOut, "  Forwarding active on %s (%s) — Ctrl+C to stop\n", catalog.ChipDisplayName(cr.gpu), cr.shape)
	<-runCtx.Done()
	return nil
}

func watchMaxCU(ctx context.Context, cl *colab.Client, maxCU, startCU float64, poll time.Duration, onExceeded func(float64)) {
	if maxCU <= 0 || startCU <= 0 || cl == nil || onExceeded == nil {
		return
	}
	if poll <= 0 {
		poll = 60 * time.Second
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	var once sync.Once
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			ccu, err := cl.FetchCCUInfo(qctx)
			cancel()
			if err == nil && ccu != nil {
				if spent := startCU - ccu.CurrentBalance; spent >= maxCU {
					once.Do(func() { onExceeded(spent) })
					return
				}
			}
		}
	}
}
