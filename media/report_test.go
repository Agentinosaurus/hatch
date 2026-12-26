package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const sample = `{"streams":[
 {"index":0,"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"avg_frame_rate":"30000/1001","nb_read_frames":"3","tags":{"title":"private"}},
 {"index":1,"codec_type":"audio","codec_name":"AAC","sample_rate":"48000","channels":2,"nb_read_packets":"2"},
 {"index":2,"codec_type":"video","codec_name":"private","avg_frame_rate":"0/0","r_frame_rate":"15/1"},
 {"index":3,"codec_type":"video","disposition":{"attached_pic":1},"nb_read_frames":"1"},
 {"index":4,"codec_type":"data"}],"format":{"filename":"private"}}`

func TestParse(t *testing.T) {
	r, err := Parse(strings.NewReader(sample))
	if err != nil || len(r.Tracks) != 3 || !r.HasDecoded("video") || r.HasDecoded("audio") {
		t.Fatal(r, err)
	}
	a, b, c := r.Tracks[0], r.Tracks[1], r.Tracks[2]
	if a.Width != 1920 || a.Height != 1080 || a.FPS != 29.97 || a.Codec != "h264" || b.Evidence != Packets || b.Codec != "aac" || b.SampleRate != 48000 || b.Channels != 2 || c.Codec != "unknown" || c.FPS != 15 || c.Evidence != Listed {
		t.Fatal(r)
	}
	wire, _ := json.Marshal(r)
	if bytes.Contains(wire, []byte("private")) {
		t.Fatal("untrusted string escaped")
	}
	r, err = Parse(strings.NewReader(`{"streams":[{"index":1,"codec_type":"audio","codec_name":"pcm_alaw","sample_rate":"960000","channels":100,"nb_read_frames":"1"},{"index":2,"codec_type":"video","codec_name":"H265","width":-1,"height":20,"avg_frame_rate":"1/0","r_frame_rate":"40000/1","nb_read_frames":"-1"}]}`))
	if err != nil || !r.HasDecoded("audio") || r.HasDecoded("video") || r.Tracks[0].SampleRate != 0 || r.Tracks[0].Channels != 0 || r.Tracks[1].Height != 0 || r.Tracks[1].FPS != 0 || r.Tracks[1].Codec != "hevc" {
		t.Fatal(r, err)
	}
}

func TestInvalid(t *testing.T) {
	var items []string
	for i := 0; i <= MaxTracks; i++ {
		items = append(items, fmt.Sprintf(`{"index":%d,"codec_type":"audio"}`, i))
	}
	for _, bad := range []string{"", "{}", sample + sample, strings.Repeat(" ", maxBytes) + sample,
		`{"streams":[{"codec_type":"video"}]}`,
		`{"streams":[{"index":-1,"codec_type":"video"}]}`,
		`{"streams":[{"index":1,"codec_type":"audio"},{"index":1,"codec_type":"video"}]}`,
		`{"streams":[` + strings.Join(items, ",") + "]}", `{"streams":[` + strings.Repeat("{},", 32) + "{}]}"} {
		if _, err := Parse(strings.NewReader(bad)); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid input accepted")
		}
	}
}

func TestAudioInputs(t *testing.T) {
	for _, test := range []struct{ platform, listing, target string }{
		{"windows", `[dev] "Camera" (video)
[dev] Alternative name "video-input"
[dev] "Headset" (audio)
[dev] Alternative name "@device_cm_fixture"
[dev] "Bad" (audio)
[dev] Alternative name "audio:video=bad"`, "audio=@device_cm_fixture"},
		{"darwin", `AVFoundation video devices:
[0] Screen
AVFoundation audio devices:
[1] Headset`, "none:1"},
		{"linux", `00-01: Speakers : playback 1
02-03: Headset : playback 1 : capture 1`, "hw:2,3"},
	} {
		devices := AudioInputs(test.platform, test.listing)
		if len(devices) != 1 || devices[0].Name != "Headset" || devices[0].Args[3] != test.target {
			t.Fatal(devices)
		}
		if len(AudioInputs(test.platform, test.listing+"\n"+test.listing)) != 0 {
			t.Fatal("ambiguous device")
		}
		encoded, _ := json.Marshal(devices)
		if string(encoded) != "[{}]" {
			t.Fatal("hardware identifier leaked")
		}
	}
	if len(AudioInputs("linux", strings.Repeat("x", 1<<20+1))) != 0 {
		t.Fatal("oversized listing")
	}
}

func TestChild(t *testing.T) {
	if os.Getenv("HATCH_SYNTHETIC_PROBE") != "yes" {
		return
	}
	switch os.Getenv("HATCH_CASE") {
	case "overflow":
		fmt.Print(strings.Repeat("x", maxBytes+1))
	case "hang":
		time.Sleep(10 * time.Second)
	case "fail":
		fmt.Fprint(os.Stderr, "private")
		os.Exit(1)
	default:
		fmt.Print(sample)
	}
	os.Exit(0)
}

func TestProbeLimits(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HATCH_SYNTHETIC_PROBE", "yes")
	input := Input{Binary: binary, Args: []string{"-i", "pipe:0"}, MultipartJPEG: true, Prepare: func(cmd *exec.Cmd) { cmd.Args = []string{binary, "-test.run=^TestChild$"} }}
	ctx := t.Context()
	for _, n := range []int{-1, 33} {
		input.PacketLimit = n
		if _, err := Probe(ctx, input); err != ErrProbe {
			t.Fatal("invalid packet budget")
		}
	}
	input.PacketLimit = 0
	if _, err := Probe(ctx, Input{}); err != ErrProbe {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Probe(cancelled, input); err != context.Canceled {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	defer writer.Close()
	input.Feed = reader
	r, err := Probe(ctx, input)
	if err != nil || len(r.Tracks) != 3 || r.Tracks[0].FPS != 0 {
		t.Fatal(r, err)
	}
	if _, err := writer.Write([]byte("ok")); err == nil {
		t.Fatal("feed not closed")
	}
	input.Feed = nil
	t.Setenv("HATCH_CASE", "fail")
	if _, err := Probe(ctx, input); err != ErrProbe {
		t.Fatal(err)
	}
	t.Setenv("HATCH_CASE", "overflow")
	if _, err := Probe(ctx, input); err != ErrInvalid {
		t.Fatal(err)
	}
	t.Setenv("HATCH_CASE", "hang")
	short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	if _, err := Probe(short, input); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
}

func TestRealProbe(t *testing.T) {
	binary := os.Getenv("HATCH_FFPROBE")
	if binary == "" {
		t.Skip("set HATCH_FFPROBE to an absolute executable path")
	}
	for _, f := range []struct {
		graph        string
		video, audio bool
	}{
		{"testsrc2=size=480x270:rate=15", true, false},
		{"sine=sample_rate=16000", false, true},
		{"testsrc2=size=480x270:rate=15[out0];sine=sample_rate=16000[out1]", true, true},
	} {
		r, err := Probe(t.Context(), Input{Binary: binary, Args: []string{"-f", "lavfi", "-i", f.graph}})
		if err != nil || r.HasDecoded("video") != f.video || r.HasDecoded("audio") != f.audio {
			t.Fatal(r, err)
		}
		for _, track := range r.Tracks {
			if track.Kind == "video" && (track.Width != 480 || track.Height != 270 || track.FPS != 15) || track.Kind == "audio" && (track.Channels != 1 || track.SampleRate != 16000) {
				t.Fatal(track)
			}
		}
	}
}

// Optional interoperability test for hosts with software encoders. All bytes
// flow between local processes. Neither program opens a camera or a file.
func TestEncodedTracks(t *testing.T) {
	encoder, probe := os.Getenv("HATCH_FFMPEG"), os.Getenv("HATCH_FFPROBE")
	if encoder == "" || probe == "" {
		t.Skip("requires FFmpeg with libx264, libx265 and libopus")
	}
	for _, tc := range []struct{ encoder, codec string }{{"libx264", "h264"}, {"libx265", "hevc"}} {
		t.Run(tc.codec, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25",
				"-f", "lavfi", "-i", "sine=sample_rate=48000", "-t", "1", "-c:v", tc.encoder,
				"-threads", "1", "-preset", "ultrafast", "-bf", "0", "-c:a", "libopus"}
			if tc.codec == "hevc" {
				args = append(args, "-x265-params", "pools=none:frame-threads=1")
			}
			cmd := exec.CommandContext(ctx, encoder, append(args, "-f", "matroska", "pipe:1")...)
			data, err := cmd.Output()
			if err != nil {
				t.Fatal("unable to encode test fixture")
			}
			report, err := Probe(ctx, Input{Binary: probe, Feed: io.NopCloser(bytes.NewReader(data)),
				Args: []string{"-protocol_whitelist", "pipe", "-f", "matroska", "-i", "pipe:0"}})
			if err != nil || !report.HasDecoded("audio") || !report.HasDecoded("video") || len(report.Tracks) != 2 ||
				report.Tracks[0].Codec != tc.codec || report.Tracks[1].Codec != "opus" || report.Tracks[0].Width != 320 || report.Tracks[1].SampleRate != 48000 {
				t.Fatal(report, err)
			}
		})
	}
}

func FuzzMedia(f *testing.F) {
	f.Add(sample)
	f.Add(`{"streams":[]}`)
	f.Fuzz(func(t *testing.T, s string) {
		r, err := Parse(strings.NewReader(s))
		if err == nil {
			if _, err := json.Marshal(r); err != nil || len(r.Tracks) > MaxTracks {
				t.Fatal("invalid report")
			}
		}
	})
}
