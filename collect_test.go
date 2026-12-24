package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseNPU(t *testing.T) {
	multi := "Core0:  12%\nCore1:  0%\n"
	if got := parseNPU(multi); !reflect.DeepEqual(got, []int{12, 0}) {
		t.Fatalf("multi: %v", got)
	}
	single := "NPU load:  42%"
	if got := parseNPU(single); !reflect.DeepEqual(got, []int{42}) {
		t.Fatalf("single: %v", got)
	}
	// Exact single-line format from RK3588 debugfs (trailing commas).
	hw := "NPU load:  Core0:  0%, Core1:  0%, Core2:  0%,"
	if got := parseNPU(hw); !reflect.DeepEqual(got, []int{0, 0, 0}) {
		t.Fatalf("hw single-line: %v", got)
	}
}

func TestParseRGA(t *testing.T) {
	txt := `num of scheduler = 3
================== load ==================
scheduler[0]: rga3_core0
         load = 0%
-----------------------------------
scheduler[1]: rga3_core1
         load = 5%
-----------------------------------
`
	names, loads := parseRGA(txt)
	if !reflect.DeepEqual(names, []string{"rga3_core0", "rga3_core1"}) || !reflect.DeepEqual(loads, []float64{0, 5}) {
		t.Fatalf("got %v %v", names, loads)
	}
}

func TestParseGPUMem(t *testing.T) {
	txt := `<dev>                <pages>
mali0                      3072
  <kctx>                  <comm>               <pid>         <pages>
  0x7f0000                chrome               1234          2048
  0x7f0100                firefox              5678          1024
`
	total, procs := parseGPUMem(txt)
	if total != 12 { // 3072 pages x 4K = 12 MB
		t.Fatalf("total MB: %d", total)
	}
	if len(procs) != 2 {
		t.Fatalf("procs: %d", len(procs))
	}
	if procs[0].comm != "chrome" || procs[0].pid != 1234 || procs[0].memMB != 8 {
		t.Fatalf("top proc: %+v", procs[0])
	}
	if procs[1].comm != "firefox" || procs[1].memMB != 4 {
		t.Fatalf("second proc: %+v", procs[1])
	}
}

func TestParseTransStat(t *testing.T) {
	txt := `     From  :   To
           :1000000000 900000000 800000000   time(ms)
*1000000000:         0         0         1       223
  900000000:         0         0         0         0
  300000000:         2         0         0     36150
Total transition : 3
`
	freqs, ms := parseTransStat(txt)
	if !reflect.DeepEqual(freqs, []uint64{1000000000, 900000000, 300000000}) {
		t.Fatalf("freqs: %v", freqs)
	}
	if !reflect.DeepEqual(ms, []float64{223, 0, 36150}) {
		t.Fatalf("ms: %v", ms)
	}
}

func TestMaliUtilizationReset(t *testing.T) {
	tests := []struct {
		name               string
		busy, idle         uint64
		prevBusy, prevIdle uint64
		primed             bool
		want               float64
	}{
		{name: "normal", busy: 150, idle: 250, prevBusy: 100, prevIdle: 200, primed: true, want: 50},
		{name: "reset", busy: 0, idle: 0, prevBusy: 100, prevIdle: 200, primed: true, want: 0},
		{name: "first sample", busy: 150, idle: 250, prevBusy: 100, prevIdle: 200, primed: false, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := maliUtilization(tc.busy, tc.idle, tc.prevBusy, tc.prevIdle, tc.primed); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPiGPULoadResetAndClamp(t *testing.T) {
	tests := []struct {
		name           string
		ts, rt         uint64
		prevTS, prevRT uint64
		primed         bool
		want           float64
	}{
		{name: "normal", ts: 200, rt: 150, prevTS: 100, prevRT: 100, primed: true, want: 50},
		{name: "counter reset", ts: 50, rt: 50, prevTS: 100, prevRT: 100, primed: true, want: 0},
		{name: "clamp", ts: 200, rt: 300, prevTS: 100, prevRT: 100, primed: true, want: 100},
		{name: "same timestamp", ts: 100, rt: 100, prevTS: 100, prevRT: 100, primed: true, want: 0},
		{name: "first sample", ts: 200, rt: 150, prevTS: 100, prevRT: 100, primed: false, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := piGPULoad(tc.ts, tc.rt, tc.prevTS, tc.prevRT, tc.primed); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCollectFreqsSkipsMissing(t *testing.T) {
	read := func(i int) (float64, error) {
		if i == 1 {
			return 0, errors.New("missing")
		}
		return float64(i+1) * 1e6, nil
	}
	want := []int{1000, -1, 3000}
	if got := collectFreqs(3, read); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	allMissing := collectFreqs(2, func(_ int) (float64, error) {
		return 0, errors.New("missing")
	})
	if allMissing != nil {
		t.Fatalf("expected nil when no frequencies are readable, got %v", allMissing)
	}
}

func TestParseMemSwap(t *testing.T) {
	tests := []struct {
		name string
		txt  string
		want [4]uint64
	}{
		{
			name: "normal",
			txt:  "MemTotal: 1048576 kB\nMemFree: 131072 kB\nMemAvailable: 262144 kB\nSwapTotal: 524288 kB\nSwapFree: 131072 kB\n",
			want: [4]uint64{768, 1024, 384, 512},
		},
		{
			name: "fallback to free",
			txt:  "MemTotal: 1048576 kB\nMemFree: 262144 kB\n",
			want: [4]uint64{768, 1024, 0, 0},
		},
		{
			name: "clamp underflow",
			txt:  "MemTotal: 1024 kB\nMemAvailable: 2048 kB\nSwapTotal: 1024 kB\nSwapFree: 2048 kB\n",
			want: [4]uint64{0, 1, 0, 1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			memU, memT, swpU, swpT := parseMemSwap(tc.txt)
			got := [4]uint64{memU, memT, swpU, swpT}
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
