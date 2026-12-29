package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"sort"
	"time"
)

var errNotFound = errors.New("API endpoint not found")

var client = http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if res.StatusCode != 200 {
		return errors.New(res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}

type program struct {
	StartAt  int64  `json:"startAt,omitempty"`
	Duration int64  `json:"duration,omitempty"`
	Name     string `json:"name"`
}
type channel struct {
	networkID, serviceID int64
	ID                   int64    `json:"id"`
	Name                 string   `json:"name"`
	Key                  int      `json:"remoteControlKeyId"`
	Current              *program `json:"current,omitempty"`
	Next                 *program `json:"next,omitempty"`
}

type source string

func (s source) channels(ctx context.Context) ([]channel, error) {
	if s == "" {
		return []channel{{ID: 1, Name: "テスト映像 A", Key: 1}, {ID: 2, Name: "テスト映像 B", Key: 2}}, nil
	}
	var services []struct {
		channel
		Type                 int
		NetworkID, ServiceID int64
		Band                 struct{ Type, Channel string } `json:"channel"`
	}
	if err := getJSON(ctx, string(s)+"/api/services", &services); err != nil {
		return nil, err
	}
	sort.Slice(services, func(i, j int) bool {
		a, b := services[i], services[j]
		if a.Key == b.Key {
			return a.ID < b.ID
		}
		return a.Key < b.Key
	})
	seen := map[string]bool{}
	list := []channel{}
	for _, v := range services {
		if v.Type != 1 || v.Band.Type != "GR" || v.ID <= 0 || seen[v.Band.Channel] {
			continue
		}
		seen[v.Band.Channel] = true
		v.channel.networkID, v.channel.serviceID = v.NetworkID, v.ServiceID
		list = append(list, v.channel)
	}
	return list, nil
}

func (s source) guide(ctx context.Context, c *channel) {
	var programs []program
	err := getJSON(ctx, fmt.Sprintf("%s/api/services/%d/programs", s, c.ID), &programs)
	if errors.Is(err, errNotFound) && c.networkID > 0 && c.serviceID > 0 {
		// Mirakurun uses a different EPG endpoint. mirakc can ignore these
		// query parameters, so don't use this path for every backend.
		var entries []struct {
			program
			NetworkID, ServiceID int64
		}
		url := fmt.Sprintf("%s/api/programs?networkId=%d&serviceId=%d", s, c.networkID, c.serviceID)
		if getJSON(ctx, url, &entries) != nil {
			return
		}
		for _, entry := range entries {
			if entry.NetworkID == c.networkID && entry.ServiceID == c.serviceID {
				programs = append(programs, entry.program)
			}
		}
	} else if err != nil {
		return
	}
	now := time.Now().UnixMilli()
	var next int64
	for _, p := range programs {
		if p.StartAt <= now && now < p.StartAt+p.Duration {
			c.Current = &p
		}
		if p.StartAt > now && (next == 0 || p.StartAt < next) {
			next = p.StartAt
			c.Next = &p
		}
	}
}

func (s source) available(ctx context.Context) bool {
	if s == "" {
		return true
	}
	var tuners []struct {
		Types                []string
		Users                []json.RawMessage
		IsFree, IsUsing      *bool
		IsAvailable, IsFault bool
	}
	if getJSON(ctx, string(s)+"/api/tuners", &tuners) != nil {
		return false
	}
	for _, t := range tuners {
		if !slices.Contains(t.Types, "GR") || !t.IsAvailable || t.IsFault || t.IsFree == nil || len(t.Users) > 0 || (t.IsUsing != nil && *t.IsUsing) {
			continue
		}
		// Mirakurun keeps the last channel tuned for a few seconds. During
		// that interval isFree and isUsing are both false and users is [].
		if *t.IsFree || (t.IsUsing != nil && t.Users != nil) {
			return true
		}
	}
	return false
}

var profiles = map[string]struct {
	width, height int
}{
	"540p":  {960, 540},
	"720p":  {1280, 720},
	"1080p": {1920, 1080},
}

// Recommended video bitrates per resolution and codec (documented in README.md).
var recommendedKbps = map[string]map[string]int{
	"540p":  {"h264": 1300, "h265": 1000, "av1": 1000},
	"720p":  {"h264": 2300, "h265": 1700, "av1": 1800},
	"1080p": {"h264": 4300, "h265": 3400, "av1": 3600},
}

func (sel selection) kbps() int {
	if sel.Bitrate != 0 {
		return sel.Bitrate
	}
	return recommendedKbps[sel.Quality][sel.Codec]
}

func (sel selection) sameStream(other selection) bool {
	return sel.Service == other.Service && sel.Quality == other.Quality && sel.Codec == other.Codec && sel.kbps() == other.kbps()
}

func (s source) encoder(ctx context.Context, sel selection, path string) *exec.Cmd {
	id := sel.Service
	profile := profiles[sel.Quality]
	rate := fmt.Sprintf("%dk", sel.kbps())
	args := []string{"-nostdin", "-loglevel", "error"}
	audio := "0:a:0"
	if s == "" {
		pattern := "testsrc2"
		if id == 2 {
			pattern = "smptebars"
		}
		audio = "1:a:0"
		args = append(args,
			"-re", "-f", "lavfi", "-i", fmt.Sprintf("%s=size=%dx%d:rate=30", pattern, profile.width, profile.height),
			"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000", id*440),
			"-vf", "format=yuv420p")
	} else {
		// A short TS probe may not determine the frame rate before decoding.
		// Keep the output at the broadcaster's nominal 29.97 fps.
		args = append(args,
			"-rw_timeout", "5000000", "-headers", "X-Mirakurun-Priority: 0\r\n", "-user_agent", "Livue",
			"-f", "mpegts", "-analyzeduration", "100000", "-probesize", "500000",
			"-threads", "2", "-i", fmt.Sprintf("%s/api/services/%d/stream", s, id),
			"-r", "30000/1001", "-vf", fmt.Sprintf("yadif=mode=send_frame,scale=%d:%d,setsar=1,format=yuv420p", profile.width, profile.height))
	}
	args = append(args, "-map", "0:v:0", "-map", audio)
	switch sel.Codec {
	case "h265":
		args = append(args, "-c:v", "libx265", "-preset", "veryfast", "-tune", "zerolatency", "-x265-params", "repeat-headers=1")
	case "av1":
		// At 8 Mbps, cpu-used 7 leaves too little headroom for 1080p30 on the reference CPU.
		speed := "7"
		if profile.height == 1080 && sel.kbps() >= 8000 {
			speed = "8"
		}
		args = append(args, "-c:v", "libaom-av1", "-usage", "realtime", "-cpu-used", speed, "-lag-in-frames", "0", "-row-mt", "1", "-threads", "6", "-strict", "experimental")
	default:
		args = append(args, "-c:v", "libx264", "-preset", "fast", "-tune", "zerolatency", "-profile:v", "baseline")
	}
	// The WebRTC reader can miss the first keyframe while negotiating.
	// Provide extra entry points only during startup, then resume GOP 15.
	args = append(args, "-bf", "0", "-g", "15",
		"-force_key_frames", "0.13,0.27,0.4,0.53,0.67,0.8",
		"-b:v", rate, "-maxrate", rate, "-bufsize", fmt.Sprintf("%dk", sel.kbps()/2),
		"-c:a", "libopus", "-ar", "48000", "-ac", "2", "-b:a", "96k",
		"-f", "rtsp", "-rtsp_transport", "tcp", "rtsp://127.0.0.1:8554/"+path)
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.WaitDelay = 60 * time.Millisecond
	return cmd
}
