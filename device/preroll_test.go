package device

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
)

func TestPreRollNative(t *testing.T) {
	path := os.Getenv("HATCH_FFMPEG")
	if !filepath.IsAbs(path) {
		t.Skip("set HATCH_FFMPEG to an absolute FFmpeg path with libx264")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	raw, e := exec.CommandContext(ctx, path, "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=128x72:rate=1", "-frames:v", "1", "-c:v", "libx264", "-f", "h264", "pipe:1").Output()
	if e != nil {
		t.Fatal(e)
	}
	var au h264.AnnexB
	if e = au.Unmarshal(raw); e != nil {
		t.Fatal(e)
	}
	enc := rtph264.Encoder{PayloadType: 96, PayloadMaxSize: 512, PacketizationMode: 1}
	if e = enc.Init(); e != nil {
		t.Fatal(e)
	}
	packets, e := enc.Encode(au)
	if e != nil || len(packets) < 2 {
		t.Fatal("packetization", e)
	}
	_, opts := loopRT(t, "", packets...)
	client, e := Connect(ctx, targetRT, opts)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := NewPreRoll(10*time.Second, 1<<20)
	feed, closeFeed := context.WithCancel(ctx)
	defer closeFeed()
	done := make(chan error, 1)
	go func() { done <- client.Video.BufferH264(feed, b) }()
	data := b.Snapshot()
	for len(data) == 0 {
		select {
		case e := <-done:
			t.Fatal(e)
		case <-time.After(5 * time.Millisecond):
			data = b.Snapshot()
		}
	}
	closeFeed()
	<-done
	decode := func(buf []byte) []byte {
		cmd := exec.CommandContext(ctx, path, "-nostdin", "-v", "error", "-f", "h264", "-i", "pipe:0", "-frames:v", "1", "-pix_fmt", "gray", "-f", "rawvideo", "pipe:1")
		cmd.Stdin = bytes.NewReader(buf)
		pixels, e := cmd.Output()
		if e != nil || len(pixels) != 128*72 {
			t.Fatal("decode", e, len(pixels))
		}
		return pixels
	}
	if !bytes.Equal(decode(raw), decode(data)) {
		t.Fatal("pre-roll pixels changed")
	}
}
