package media

import (
	"regexp"
	"strconv"
	"strings"
)

// AudioInput names one local capture endpoint. Keep both fields local.
// Re-enumerate before opening a selection, as device numbers may change.
type AudioInput struct {
	Name string   `json:"-"`
	Args []string `json:"-"`
}

var (
	directAudio = regexp.MustCompile(`"([^"]+)" \(audio\)\s*$`)
	alternative = regexp.MustCompile(`Alternative name "([^"]+)"\s*$`)
	appleAudio  = regexp.MustCompile(`\[([0-9]{1,5})\] (.+)$`)
	alsa        = regexp.MustCompile(`^([0-9]{1,4})-([0-9]{1,4}): ([^:]+).*: capture [1-9][0-9]*\s*$`)
)

// AudioInputs parses FFmpeg device listings (windows/darwin) or a Linux
// /proc/asound/pcm listing. It never requests access or opens a device.
// Only capture endpoints with unambiguous identifiers are returned.
func AudioInputs(platform, listing string) []AudioInput {
	if len(listing) > 1<<20 {
		return nil
	}
	var result []AudioInput
	add := func(name, format, device string) {
		if len(result) < 128 && name != "" && len(name) <= 512 && len(device) <= 2048 && !strings.ContainsAny(name+device, "\r\n\x00") {
			result = append(result, AudioInput{name, []string{"-f", format, "-i", device}})
		}
	}
	audio := false
	var pending string
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		switch platform {
		case "windows":
			// Require the alternative ID instead of a potentially ambiguous friendly name.
			if m := directAudio.FindStringSubmatch(line); m != nil {
				pending = m[1]
				continue
			}
			if m := alternative.FindStringSubmatch(line); pending != "" && m != nil && !strings.Contains(m[1], ":") {
				add(pending, "dshow", "audio="+m[1])
			}
			pending = ""
		case "darwin":
			if strings.Contains(line, "AVFoundation audio devices:") {
				audio = true
				continue
			}
			if strings.Contains(line, "AVFoundation video devices:") {
				audio = false
				continue
			}
			if m := appleAudio.FindStringSubmatch(line); audio && m != nil {
				add(m[2], "avfoundation", "none:"+m[1])
			}
		case "linux":
			if m := alsa.FindStringSubmatch(line); m != nil {
				card, _ := strconv.Atoi(m[1])
				dev, _ := strconv.Atoi(m[2])
				add(strings.TrimSpace(m[3]), "alsa", "hw:"+strconv.Itoa(card)+","+strconv.Itoa(dev))
			}
		}
	}
	counts := map[string]int{}
	for _, d := range result {
		counts[d.Args[3]]++
	}
	unique := result[:0]
	for _, d := range result {
		if counts[d.Args[3]] == 1 {
			unique = append(unique, d)
		}
	}
	return unique
}
