package session

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type formatProbePacket struct {
	packet.MapInfoRequest
	formatted bool
}

func (pk *formatProbePacket) String() string {
	pk.formatted = true
	return "&{}"
}

func TestHandlePacketSkipsFormattingWhenDebugDisabled(t *testing.T) {
	s := &Session{conf: Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	pk := &formatProbePacket{}
	if err := s.handlePacket(pk, nil, nil); err != nil {
		t.Fatal(err)
	}
	if pk.formatted {
		t.Fatal("formatted an unhandled packet with debug logging disabled")
	}
}

func TestHandlePacketLogsUnhandledPacket(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := &Session{conf: Config{Log: log}}
	if err := s.handlePacket(&packet.MapInfoRequest{MapID: 42}, nil, nil); err != nil {
		t.Fatal(err)
	}
	var record map[string]string
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["level"] != "DEBUG" || record["msg"] != "unhandled packet" ||
		record["packet"] != "*packet.MapInfoRequest" || record["data"] != "{MapID:42 ClientPixels:[]}" {
		t.Fatalf("unexpected log record: %v", record)
	}
}

func BenchmarkHandlePacketUnhandled(b *testing.B) {
	s := &Session{conf: Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	s.registerHandlers()
	pk := &packet.MapInfoRequest{MapID: 1, ClientPixels: make([]protocol.PixelRequest, 1024)}
	b.ReportAllocs()
	for b.Loop() {
		if err := s.handlePacket(pk, nil, nil); err != nil {
			b.Fatal(err)
		}
	}
}
