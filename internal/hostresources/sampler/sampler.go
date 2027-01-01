package sampler

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"

	"roboticus/internal/hostresources"
)

var (
	samplerMu sync.RWMutex
	samplerFn = sampleLive
)

func SetSamplerForTests(fn func(context.Context) hostresources.Snapshot) func() {
	samplerMu.Lock()
	prev := samplerFn
	samplerFn = fn
	samplerMu.Unlock()
	return func() {
		samplerMu.Lock()
		samplerFn = prev
		samplerMu.Unlock()
	}
}

func Sample(ctx context.Context) hostresources.Snapshot {
	samplerMu.RLock()
	fn := samplerFn
	samplerMu.RUnlock()
	if fn == nil {
		return hostresources.Snapshot{CollectedAt: time.Now().UTC().Format(time.RFC3339)}
	}
	return fn(ctx)
}

func sampleLive(ctx context.Context) hostresources.Snapshot {
	sampleCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < 250*time.Millisecond {
			cancel()
			sampleCtx, cancel = context.WithTimeout(context.Background(), remaining)
			defer cancel()
		}
	}

	out := hostresources.Snapshot{
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
	}
	recordErr := func(label string, err error) {
		if err == nil {
			return
		}
		out.Errors = append(out.Errors, label+": "+err.Error())
	}

	if pct, err := cpu.PercentWithContext(sampleCtx, 0, false); err != nil {
		recordErr("cpu", err)
	} else if len(pct) > 0 {
		out.CPUPercent = pct[0]
	}

	if avg, err := load.AvgWithContext(sampleCtx); err != nil {
		recordErr("load", err)
	} else {
		out.Load1 = avg.Load1
		out.Load5 = avg.Load5
		out.Load15 = avg.Load15
	}

	if vm, err := mem.VirtualMemoryWithContext(sampleCtx); err != nil {
		recordErr("memory", err)
	} else {
		out.MemoryTotalBytes = vm.Total
		out.MemoryAvailableBytes = vm.Available
		out.MemoryUsedBytes = vm.Used
		out.MemoryUsedPercent = vm.UsedPercent
	}

	if sm, err := mem.SwapMemoryWithContext(sampleCtx); err != nil {
		recordErr("swap", err)
	} else {
		out.SwapTotalBytes = sm.Total
		out.SwapUsedBytes = sm.Used
		out.SwapUsedPercent = sm.UsedPercent
	}

	if current, err := process.NewProcessWithContext(sampleCtx, int32(os.Getpid())); err != nil {
		recordErr("kopos_process", err)
	} else if info, err := current.MemoryInfoWithContext(sampleCtx); err != nil {
		recordErr("kopos_rss", err)
	} else if info != nil {
		out.KoposRSSBytes = info.RSS
	}

	if procs, err := process.ProcessesWithContext(sampleCtx); err != nil {
		recordErr("processes", err)
	} else {
		var ollamaRSS, localModelRSS uint64
		for _, proc := range procs {
			name, err := proc.NameWithContext(sampleCtx)
			if err != nil {
				continue
			}
			name = strings.ToLower(strings.TrimSpace(name))
			isOllama := name == "ollama" || strings.Contains(name, "ollama")
			isLlama := strings.Contains(name, "llama-server") || strings.Contains(name, "llama_server")
			if !isOllama && !isLlama {
				continue
			}
			if info, err := proc.MemoryInfoWithContext(sampleCtx); err == nil && info != nil {
				if isOllama {
					ollamaRSS += info.RSS
				} else {
					localModelRSS += info.RSS
				}
			}
		}
		out.OllamaRSSBytes = ollamaRSS
		out.LocalModelRSSBytes = localModelRSS
	}

	return out
}
