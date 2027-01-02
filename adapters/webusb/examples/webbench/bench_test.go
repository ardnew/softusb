package main

import (
	"strings"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestDiscoverTargetsBulkAndISO(t *testing.T) {
	// Matches examples/hw/rp2040-bench: IF 0 Alt 0 (Bulk) + Alt 1 (Bulk + ISO 256B).
	raw := []byte{
		9, 0x02, 69, 0, 1, 1, 0, 0x80, 250,
		9, 0x04, 0, 0, 2, 0xFF, 0, 0, 0,
		7, 0x05, 0x01, 0x02, 64, 0, 0,
		7, 0x05, 0x81, 0x02, 64, 0, 0,
		9, 0x04, 0, 1, 4, 0xFF, 0, 0, 0,
		7, 0x05, 0x01, 0x02, 64, 0, 0,
		7, 0x05, 0x81, 0x02, 64, 0, 0,
		7, 0x05, 0x02, 0x01, 0x00, 1, 1,
		7, 0x05, 0x82, 0x01, 0x00, 1, 1,
	}
	cfg, c := usb.ParseConfig(raw, usb.Full)
	if c != usb.OK {
		t.Fatalf("ParseConfig: %v", c)
	}
	targets := DiscoverTargets(cfg)
	if len(targets) != 4 {
		t.Fatalf("got %d targets, want 4: %+v", len(targets), targets)
	}
	if targets[0].Mode != ModeBulkIn || targets[0].Alternate != 0 || targets[0].Endpoint != 0x81 {
		t.Fatalf("unexpected BulkIn target: %+v", targets[0])
	}
	if targets[1].Mode != ModeBulkOut || targets[1].Alternate != 0 || targets[1].Endpoint != 0x01 {
		t.Fatalf("unexpected BulkOut target: %+v", targets[1])
	}
	if targets[2].Mode != ModeISOIn || targets[2].Alternate != 1 || targets[2].Endpoint != 0x82 || targets[2].MaxPacketSize != 256 {
		t.Fatalf("unexpected ISOIn target: %+v", targets[2])
	}
	if targets[3].Mode != ModeISOOut || targets[3].Alternate != 1 || targets[3].Endpoint != 0x02 || targets[3].MaxPacketSize != 256 {
		t.Fatalf("unexpected ISOOut target: %+v", targets[3])
	}
}

func TestHistogramAndStats(t *testing.T) {
	var s Stats
	s.Reset(1000)

	for i := 0; i < 80; i++ {
		s.Record(4096, usb.OK, 600, nil) // 0.5-1ms bucket
	}
	for i := 0; i < 15; i++ {
		s.Record(4096, usb.OK, 1500, nil) // 1-2ms bucket
	}
	for i := 0; i < 5; i++ {
		s.Record(4096, usb.OK, 5000, nil) // 4-8ms bucket
	}
	s.Tick(2000) // 1 second elapsed

	if s.TotalBytes != 100*4096 {
		t.Fatalf("TotalBytes=%d, want %d", s.TotalBytes, 100*4096)
	}
	if p50 := s.Latency.Percentile(50); p50 != 1000 {
		t.Fatalf("p50=%v, want 1000us", p50)
	}
	if p95 := s.Latency.Percentile(95); p95 != 2000 {
		t.Fatalf("p95=%v, want 2000us", p95)
	}
	if p99 := s.Latency.Percentile(99); p99 != 5000 {
		t.Fatalf("p99=%v, want 5000us", p99)
	}

	s.Tick(3000)
	htmlOut := RenderHTML(&s, 3000, Target{Mode: ModeBulkIn, Endpoint: 0x81, MaxPacketSize: 64}, 8, 4096, 0)
	for _, want := range []string{"Live Throughput", "0.5–1ms", "QD=8", "<svg class=\"spark\""} {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("RenderHTML missing %q", want)
		}
	}
}

func TestComputeTransferGeometry(t *testing.T) {
	bulk := Target{Mode: ModeBulkIn, MaxPacketSize: 64}
	if b, p := ComputeTransferGeometry(bulk, 16384, 32); b != 16384 || p != 0 {
		t.Fatalf("bulk geometry = (%d, %d), want (16384, 0)", b, p)
	}
	iso := Target{Mode: ModeISOIn, MaxPacketSize: 256}
	if b, p := ComputeTransferGeometry(iso, 4096, 32); b != 4096 || p != 16 {
		t.Fatalf("iso geometry = (%d, %d), want (4096, 16)", b, p)
	}
	if b, p := ComputeTransferGeometry(iso, 65536, 32); b != 32*256 || p != 32 {
		t.Fatalf("iso clamped geometry = (%d, %d), want (%d, 32)", b, p, 32*256)
	}
}
