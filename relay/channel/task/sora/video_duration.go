package sora

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/abema/go-mp4"
)

const (
	maxReferenceVideos                   = 64
	defaultReferenceVideoRangeProbeBytes = 1024 * 1024
)

var referenceVideoDurationProbeTimeout = 45 * time.Second

func referenceVideoURLFromItem(item map[string]any) (string, error) {
	raw, ok := item["video_url"]
	if !ok {
		return "", fmt.Errorf("reference video item missing video_url")
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("reference video url is empty")
		}
		return strings.TrimSpace(v), nil
	case map[string]any:
		url, _ := v["url"].(string)
		if strings.TrimSpace(url) == "" {
			return "", fmt.Errorf("reference video url is empty")
		}
		return strings.TrimSpace(url), nil
	default:
		return "", fmt.Errorf("reference video url has invalid format")
	}
}

func measureVideoSeconds(ctx context.Context, generation int, urls []string) (*relaycommon.VideoSeconds, error) {
	if len(urls) > maxReferenceVideos {
		return nil, fmt.Errorf("at most %d reference videos are supported", maxReferenceVideos)
	}
	ctx, cancel := context.WithTimeout(ctx, referenceVideoDurationProbeTimeout)
	defer cancel()
	firstIndex := make(map[string]int, len(urls))
	result := &relaycommon.VideoSeconds{Generation: generation}
	for i, raw := range urls {
		raw = strings.TrimSpace(raw)
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return nil, fmt.Errorf("reference video %d requires an HTTP(S) URL", i+1)
		}
		var probe relaycommon.ReferenceVideoProbe
		if first, ok := firstIndex[raw]; ok {
			probe = result.ReferenceProbes[first]
			probe.ReusedFrom = first + 1
		} else {
			probe, err = detectReferenceVideoDuration(ctx, raw)
			if ctx.Err() != nil {
				return nil, fmt.Errorf("reference video %d duration detection timed out or was canceled", i+1)
			}
			if err != nil || !(probe.DurationSeconds > 0 && probe.DurationSeconds <= relaycommon.MaxTaskDurationSeconds) {
				return nil, fmt.Errorf("cannot measure reference video %d: supply an accessible MP4/MOV with a valid duration", i+1)
			}
			firstIndex[raw] = i
		}
		result.ReferenceProbes = append(result.ReferenceProbes, probe)
		result.Reference += int(math.Ceil(probe.DurationSeconds))
	}
	return result, nil
}

func detectReferenceVideoDuration(ctx context.Context, videoURL string) (relaycommon.ReferenceVideoProbe, error) {
	seconds, rangeErr := detectReferenceVideoDurationByRange(ctx, videoURL)
	if rangeErr == nil {
		return relaycommon.ReferenceVideoProbe{Method: relaycommon.ReferenceVideoHeaderProbe, DurationSeconds: seconds}, nil
	}
	seconds, fullErr := detectReferenceVideoDurationByFullDownload(ctx, videoURL)
	if fullErr == nil {
		return relaycommon.ReferenceVideoProbe{Method: relaycommon.ReferenceVideoFullDownload, DurationSeconds: seconds}, nil
	}
	return relaycommon.ReferenceVideoProbe{}, fmt.Errorf("range probe failed: %v; full download failed: %w", rangeErr, fullErr)
}

func detectReferenceVideoDurationByRange(ctx context.Context, videoURL string) (float64, error) {
	resp, err := doReferenceVideoRequest(ctx, videoURL, fmt.Sprintf("bytes=0-%d", defaultReferenceVideoRangeProbeBytes-1))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return 0, fmt.Errorf("unexpected status code %d", resp.StatusCode)
	}
	data, err := readBodyLimit(resp.Body, defaultReferenceVideoRangeProbeBytes, false)
	if err != nil {
		return 0, err
	}
	return parseMP4DurationSeconds(data)
}

func detectReferenceVideoDurationByFullDownload(ctx context.Context, videoURL string) (float64, error) {
	resp, err := doReferenceVideoRequest(ctx, videoURL, "")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return 0, fmt.Errorf("unexpected status code %d", resp.StatusCode)
	}
	data, err := readBodyLimit(resp.Body, maxReferenceVideoDownloadBytes(), true)
	if err != nil {
		return 0, err
	}
	return parseMP4DurationSeconds(data)
}

func doReferenceVideoRequest(ctx context.Context, videoURL string, rangeHeader string) (*http.Response, error) {
	if err := service.ValidateSSRFProtectedFetchURL(videoURL); err != nil {
		return nil, err
	}
	if system_setting.EnableWorker() {
		headers := map[string]string{}
		if rangeHeader != "" {
			headers["Range"] = rangeHeader
		}
		return service.DoWorkerRequestWithContext(ctx, &service.WorkerRequest{
			URL:     videoURL,
			Key:     system_setting.WorkerValidKey,
			Headers: headers,
		})
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, videoURL, nil)
	if err != nil {
		return nil, err
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	client := service.GetSSRFProtectedHTTPClient()
	if client == nil {
		return nil, fmt.Errorf("media fetch client is unavailable")
	}
	return client.Do(req)
}

func readBodyLimit(r io.Reader, maxBytes int64, failOnOverflow bool) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		if failOnOverflow {
			return nil, fmt.Errorf("reference video exceeds %d bytes", maxBytes)
		}
		data = data[:maxBytes]
	}
	return data, nil
}

func maxReferenceVideoDownloadBytes() int64 {
	maxMB := constant.MaxFileDownloadMB
	if maxMB <= 0 {
		maxMB = 64
	}
	return int64(maxMB) << 20
}

func parseMP4DurationSeconds(data []byte) (float64, error) {
	info, err := mp4.Probe(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	if info.Timescale > 0 && info.Duration > 0 {
		return float64(info.Duration) / float64(info.Timescale), nil
	}
	var maxSeconds float64
	for _, track := range info.Tracks {
		if track.Timescale == 0 || track.Duration == 0 {
			continue
		}
		seconds := float64(track.Duration) / float64(track.Timescale)
		if seconds > maxSeconds {
			maxSeconds = seconds
		}
	}
	if maxSeconds > 0 {
		return maxSeconds, nil
	}
	return 0, fmt.Errorf("mp4 duration not found")
}
