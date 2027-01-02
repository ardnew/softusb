package main

import (
	"fmt"
	"html"
	"math"
	"strings"

	"github.com/ardnew/softusb/usb"
)

// Mode identifies the transfer direction and type being benchmarked.
type Mode uint8

const (
	ModeBulkIn Mode = iota
	ModeBulkOut
	ModeISOIn
	ModeISOOut
)

func (m Mode) String() string {
	switch m {
	case ModeBulkIn:
		return "Bulk IN"
	case ModeBulkOut:
		return "Bulk OUT"
	case ModeISOIn:
		return "ISO IN"
	case ModeISOOut:
		return "ISO OUT"
	default:
		return "Unknown"
	}
}

func (m Mode) IsISO() bool {
	return m == ModeISOIn || m == ModeISOOut
}

func (m Mode) IsIn() bool {
	return m == ModeBulkIn || m == ModeISOIn
}

// Target describes a discovered benchmarkable endpoint in a configuration.
type Target struct {
	Mode          Mode
	Interface     uint8
	Alternate     uint8
	InterfaceCls  uint8
	Endpoint      usb.EndpointAddress
	MaxPacketSize uint16
	Interval      uint8
}

func (t Target) Label() string {
	return fmt.Sprintf("%s — IF %d Alt %d EP 0x%02X (%d B MPS)",
		t.Mode, t.Interface, t.Alternate, uint8(t.Endpoint), t.MaxPacketSize)
}

// DiscoverTargets scans cfg and returns at most one best Target per Mode,
// preferring vendor-specific interfaces (class 0xFF) and the lowest alternate
// setting with a non-zero MaxPacketSize.
func DiscoverTargets(cfg usb.ConfigView) []Target {
	var best [4]Target
	var have [4]bool

	better := func(cand, cur Target) bool {
		candVendor := cand.InterfaceCls == 0xFF
		curVendor := cur.InterfaceCls == 0xFF
		if candVendor != curVendor {
			return candVendor
		}
		if cand.Alternate != cur.Alternate {
			return cand.Alternate < cur.Alternate
		}
		return cand.MaxPacketSize > cur.MaxPacketSize
	}

	for i := uint16(0); ; i++ {
		id, ok := cfg.InterfaceAt(i)
		if !ok {
			break
		}
		for j := uint8(0); j < id.NumEndpoints; j++ {
			ep, ok := cfg.Endpoint(id.Number, id.Alternate, j)
			if !ok {
				continue
			}
			mps := ep.MaxPacketSize & 0x07FF
			if mps == 0 {
				continue
			}
			var mode Mode
			switch ep.TransferType() {
			case usb.Bulk:
				if ep.Address.Direction() == usb.In {
					mode = ModeBulkIn
				} else {
					mode = ModeBulkOut
				}
			case usb.Isochronous:
				if ep.Address.Direction() == usb.In {
					mode = ModeISOIn
				} else {
					mode = ModeISOOut
				}
			default:
				continue
			}
			cand := Target{
				Mode:          mode,
				Interface:     id.Number,
				Alternate:     id.Alternate,
				InterfaceCls:  id.Class,
				Endpoint:      ep.Address,
				MaxPacketSize: mps,
				Interval:      ep.Interval,
			}
			if !have[mode] || better(cand, best[mode]) {
				best[mode] = cand
				have[mode] = true
			}
		}
	}

	out := make([]Target, 0, 4)
	for m := ModeBulkIn; m <= ModeISOOut; m++ {
		if have[m] {
			out = append(out, best[m])
		}
	}
	return out
}

// ComputeTransferGeometry returns the buffer byte length and ISO packet count
// for a given target and requested payload size.
func ComputeTransferGeometry(target Target, requestedBytes, maxIsoPackets int) (bufLen, isoPackets int) {
	if requestedBytes < 1 {
		requestedBytes = 64
	}
	if !target.Mode.IsISO() {
		return requestedBytes, 0
	}
	mps := int(target.MaxPacketSize)
	if mps < 1 {
		mps = 64
	}
	if maxIsoPackets < 1 {
		maxIsoPackets = 32
	}
	pkts := (requestedBytes + mps - 1) / mps
	if pkts < 1 {
		pkts = 1
	}
	if pkts > maxIsoPackets {
		pkts = maxIsoPackets
	}
	return pkts * mps, pkts
}

// Log-spaced latency histogram upper bounds in microseconds.
var histBoundsUS = [12]float64{
	250,    // < 0.25 ms
	500,    // 0.25 - 0.5 ms
	1000,   // 0.5 - 1 ms
	2000,   // 1 - 2 ms
	4000,   // 2 - 4 ms
	8000,   // 4 - 8 ms
	16000,  // 8 - 16 ms
	32000,  // 16 - 32 ms
	64000,  // 32 - 64 ms
	128000, // 64 - 128 ms
	256000, // 128 - 256 ms
	math.Inf(1),
}

var histLabels = [12]string{
	"<0.25ms",
	"0.25–0.5ms",
	"0.5–1ms",
	"1–2ms",
	"2–4ms",
	"4–8ms",
	"8–16ms",
	"16–32ms",
	"32–64ms",
	"64–128ms",
	"128–256ms",
	">=256ms",
}

// Histogram tracks per-transfer completion latency in log-spaced buckets.
type Histogram struct {
	Buckets [12]uint64
	Count   uint64
	MinUS   float64
	MaxUS   float64
	SumUS   float64
}

func (h *Histogram) Observe(us float64) {
	if us < 0 {
		us = 0
	}
	if h.Count == 0 || us < h.MinUS {
		h.MinUS = us
	}
	if us > h.MaxUS {
		h.MaxUS = us
	}
	h.SumUS += us
	h.Count++
	for i, bound := range histBoundsUS {
		if us < bound {
			h.Buckets[i]++
			return
		}
	}
	h.Buckets[len(h.Buckets)-1]++
}

// Percentile estimates the p-th percentile (0..100) in microseconds from bucket bounds.
func (h Histogram) Percentile(p float64) float64 {
	if h.Count == 0 {
		return 0
	}
	if p <= 0 {
		return h.MinUS
	}
	if p >= 100 {
		return h.MaxUS
	}
	rank := uint64(math.Ceil((p / 100.0) * float64(h.Count)))
	if rank < 1 {
		rank = 1
	}
	var cum uint64
	for i, c := range h.Buckets {
		cum += c
		if cum >= rank {
			if i == len(h.Buckets)-1 {
				return h.MaxUS
			}
			hi := histBoundsUS[i]
			if h.MaxUS < hi {
				return h.MaxUS
			}
			return hi
		}
	}
	return h.MaxUS
}

// Stats aggregates live and cumulative throughput + latency metrics.
type Stats struct {
	StartMS     float64
	WindowMS    float64
	WindowBytes uint64
	WindowXfers uint64

	TotalBytes     uint64
	TotalTransfers uint64
	Errors         uint64
	ISOPacketsOK   uint64
	ISOPacketsErr  uint64

	LiveMBs  float64
	LiveXps  float64
	History  [60]float64
	HistLen  int
	HistHead int

	Latency Histogram
}

func (s *Stats) Reset(nowMS float64) {
	*s = Stats{StartMS: nowMS, WindowMS: nowMS}
}

func (s *Stats) Record(bytes int, status usb.Code, latencyUS float64, packets []usb.PacketResult) {
	s.TotalTransfers++
	s.WindowXfers++
	if status != usb.OK {
		s.Errors++
	}
	if bytes > 0 {
		s.TotalBytes += uint64(bytes)
		s.WindowBytes += uint64(bytes)
	}
	for _, p := range packets {
		if p.Status == usb.OK {
			s.ISOPacketsOK++
		} else {
			s.ISOPacketsErr++
		}
	}
	s.Latency.Observe(latencyUS)
}

// Tick updates live window MB/s and appends a point to the sparkline history.
func (s *Stats) Tick(nowMS float64) {
	dt := nowMS - s.WindowMS
	if dt <= 0 {
		return
	}
	s.LiveMBs = (float64(s.WindowBytes) / (1024.0 * 1024.0)) / (dt / 1000.0)
	s.LiveXps = float64(s.WindowXfers) / (dt / 1000.0)
	s.WindowBytes = 0
	s.WindowXfers = 0
	s.WindowMS = nowMS

	s.History[s.HistHead] = s.LiveMBs
	s.HistHead = (s.HistHead + 1) % len(s.History)
	if s.HistLen < len(s.History) {
		s.HistLen++
	}
}

func (s *Stats) AvgMBs(nowMS float64) float64 {
	dt := nowMS - s.StartMS
	if dt <= 0 {
		return 0
	}
	return (float64(s.TotalBytes) / (1024.0 * 1024.0)) / (dt / 1000.0)
}

func (s *Stats) SparklinePoints() []float64 {
	if s.HistLen == 0 {
		return nil
	}
	out := make([]float64, s.HistLen)
	start := (s.HistHead - s.HistLen + len(s.History)) % len(s.History)
	for i := 0; i < s.HistLen; i++ {
		out[i] = s.History[(start+i)%len(s.History)]
	}
	return out
}

func formatBytes(n uint64) string {
	switch {
	case n >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1024*1024*1024))
	case n >= 1024*1024:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatLatencyMS(us float64) string {
	return fmt.Sprintf("%.2f ms", us/1000.0)
}

// RenderHTML formats the live benchmark dashboard (KPIs, sparkline SVG, and latency histogram).
func RenderHTML(s *Stats, nowMS float64, target Target, queueDepth, bufLen, isoPackets int) string {
	var b strings.Builder
	avgMBs := s.AvgMBs(nowMS)
	elapsed := (nowMS - s.StartMS) / 1000.0
	if elapsed < 0 {
		elapsed = 0
	}

	b.WriteString(`<div class="kpi-grid">`)
	writeKPI(&b, "Live Throughput", fmt.Sprintf("%.3f MB/s", s.LiveMBs), fmt.Sprintf("%.0f xfers/s", s.LiveXps))
	writeKPI(&b, "Average Throughput", fmt.Sprintf("%.3f MB/s", avgMBs), fmt.Sprintf("%s in %.1fs", formatBytes(s.TotalBytes), elapsed))
	writeKPI(&b, "Latency p50 / p95 / p99",
		formatLatencyMS(s.Latency.Percentile(50)),
		fmt.Sprintf("p95 %s · p99 %s", formatLatencyMS(s.Latency.Percentile(95)), formatLatencyMS(s.Latency.Percentile(99))))
	errSub := fmt.Sprintf("%d xfers · %d err", s.TotalTransfers, s.Errors)
	if isoPackets > 0 {
		errSub = fmt.Sprintf("ISO pkts %d ok / %d err", s.ISOPacketsOK, s.ISOPacketsErr)
	}
	writeKPI(&b, "Pipeline", fmt.Sprintf("QD=%d × %s", queueDepth, formatBytes(uint64(bufLen))), errSub)
	b.WriteString(`</div>`)

	// Sparkline card.
	pts := s.SparklinePoints()
	b.WriteString(`<div class="card"><h3>Throughput History (MB/s) — `)
	b.WriteString(html.EscapeString(target.Label()))
	b.WriteString(`</h3>`)
	if len(pts) >= 2 {
		maxV := 0.01
		for _, v := range pts {
			if v > maxV {
				maxV = v
			}
		}
		const w, h = 600.0, 90.0
		var poly strings.Builder
		for i, v := range pts {
			x := float64(i) * (w / float64(len(pts)-1))
			y := h - (v/maxV)*(h-12.0) - 4.0
			fmt.Fprintf(&poly, "%.1f,%.1f ", x, y)
		}
		fmt.Fprintf(&b,
			`<svg class="spark" viewBox="0 0 %.0f %.0f" preserveAspectRatio="none">`+
				`<polyline fill="none" stroke="#60a5fa" stroke-width="2" points="%s"/>`+
				`<text x="6" y="14" fill="#94a3b8" font-size="11">peak %.3f MB/s</text>`+
				`</svg>`,
			w, h, strings.TrimSpace(poly.String()), maxV)
	} else {
		b.WriteString(`<div class="muted">Collecting samples…</div>`)
	}
	b.WriteString(`</div>`)

	// Latency histogram card.
	b.WriteString(`<div class="card"><h3>Transfer Completion Latency Histogram</h3>`)
	if s.Latency.Count == 0 {
		b.WriteString(`<div class="muted">No completed transfers yet.</div>`)
	} else {
		var maxCount uint64
		for _, c := range s.Latency.Buckets {
			if c > maxCount {
				maxCount = c
			}
		}
		b.WriteString(`<div class="hist">`)
		for i, c := range s.Latency.Buckets {
			if c == 0 {
				continue
			}
			pct := 100.0 * float64(c) / float64(s.Latency.Count)
			barPct := 100.0 * float64(c) / float64(maxCount)
			fmt.Fprintf(&b,
				`<div class="hist-row">`+
					`<span class="hist-lbl">%s</span>`+
					`<span class="hist-track"><span class="hist-bar" style="width:%.1f%%"></span></span>`+
					`<span class="hist-val">%d (%.1f%%)</span>`+
					`</div>`,
				html.EscapeString(histLabels[i]), barPct, c, pct)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)

	return b.String()
}

func writeKPI(b *strings.Builder, label, value, sub string) {
	fmt.Fprintf(b,
		`<div class="kpi"><div class="kpi-lbl">%s</div><div class="kpi-val">%s</div><div class="kpi-sub">%s</div></div>`,
		html.EscapeString(label), html.EscapeString(value), html.EscapeString(sub))
}
