package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Input must come from a trusted host adapter, never directly from a request.
// Args consists of input options followed by "-i", input. For streamed bytes
// supply a Feed that unblocks Read on Close. Probe takes ownership of it.
// Binary is the absolute path to the host's trusted ffprobe installation.
type Input struct {
	Binary        string
	Args          []string
	Feed          io.ReadCloser
	PacketLimit   int             // 1–32. Zero uses 32.
	MultipartJPEG bool            // Sample one image and suppress the demuxer's invented FPS.
	Prepare       func(*exec.Cmd) // Optional platform-specific process containment.
}

var ErrProbe = errors.New("media: unable to inspect input")

type limitedOutput struct {
	buf      bytes.Buffer
	cancel   context.CancelFunc
	overflow bool
}

func (o *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > maxBytes-o.buf.Len() {
		o.overflow = true
		o.cancel()
		return 0, ErrInvalid
	}
	return o.buf.Write(p)
}

// Probe inspects at most 32 packets after stream identification. Pass a
// shorter context deadline when appropriate. No frame or tag is exported.
func Probe(parent context.Context, in Input) (Report, error) {
	if in.Feed != nil {
		defer in.Feed.Close()
	}
	if err := parent.Err(); err != nil {
		return Report{}, err
	}
	if !filepath.IsAbs(in.Binary) || len(in.Args) < 2 || in.Args[len(in.Args)-2] != "-i" {
		return Report{}, ErrProbe
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if in.PacketLimit < 0 || in.PacketLimit > 32 {
		return Report{}, ErrProbe
	}
	limit := in.PacketLimit
	if limit == 0 {
		limit = 32
	}
	if in.MultipartJPEG {
		limit = 1
	}
	interval := "%+#" + strconv.Itoa(limit)
	args := []string{"-v", "error", "-max_alloc", "67108864", "-max_streams", "32", "-threads", "1",
		"-probesize", "2000000", "-analyzeduration", "1500000", "-read_intervals", interval,
		"-count_frames", "-count_packets", "-show_entries",
		"stream=index,codec_type,codec_name,width,height,avg_frame_rate,r_frame_rate,sample_rate,channels,nb_read_frames,nb_read_packets:stream_disposition=attached_pic", "-of", "json"}
	cmd := exec.CommandContext(ctx, in.Binary, append(args, in.Args...)...)
	if in.Prepare != nil {
		in.Prepare(cmd)
	}
	cmd.Env = []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "FFREPORT=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.WaitDelay = time.Second
	out := &limitedOutput{cancel: cancel}
	cmd.Stdout = out
	var stdin io.WriteCloser
	if in.Feed != nil {
		var err error
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return Report{}, ErrProbe
		}
		defer stdin.Close()
	}
	if err := cmd.Start(); err != nil {
		return Report{}, ErrProbe
	}
	if stdin != nil {
		go func() { _, _ = io.Copy(stdin, in.Feed); _ = stdin.Close() }()
	}
	err := cmd.Wait()
	if out.overflow {
		return Report{}, ErrInvalid
	}
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if err != nil {
		return Report{}, ErrProbe
	}
	report, err := Parse(&out.buf)
	if in.MultipartJPEG {
		for i := range report.Tracks {
			report.Tracks[i].FPS = 0
		}
	}
	return report, err
}
