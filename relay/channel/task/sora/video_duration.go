package sora

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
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
			if errors.Is(err, errUnverifiedVideoTiming) {
				return nil, fmt.Errorf("reference video %d: %w", i+1, errUnverifiedVideoTiming)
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
	rangeHeader := fmt.Sprintf("bytes=0-%d", defaultReferenceVideoRangeProbeBytes-1)
	seconds, rangeErr := fetchReferenceVideoDuration(ctx, videoURL, rangeHeader, defaultReferenceVideoRangeProbeBytes)
	if rangeErr == nil {
		return relaycommon.ReferenceVideoProbe{Method: relaycommon.ReferenceVideoHeaderProbe, DurationSeconds: seconds}, nil
	}
	if errors.Is(rangeErr, errUnverifiedVideoTiming) || ctx.Err() != nil {
		return relaycommon.ReferenceVideoProbe{}, rangeErr
	}
	seconds, fullErr := fetchReferenceVideoDuration(ctx, videoURL, "", maxReferenceVideoDownloadBytes())
	if fullErr == nil {
		return relaycommon.ReferenceVideoProbe{Method: relaycommon.ReferenceVideoFullDownload, DurationSeconds: seconds}, nil
	}
	return relaycommon.ReferenceVideoProbe{}, fmt.Errorf("range probe failed: %v; full download failed: %w", rangeErr, fullErr)
}

func fetchReferenceVideoDuration(ctx context.Context, videoURL, rangeHeader string, limit int64) (float64, error) {
	resp, err := doReferenceVideoRequest(ctx, videoURL, rangeHeader)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	fullResponse := resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNonAuthoritativeInfo
	if !fullResponse && resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("unexpected status code %d", resp.StatusCode)
	}
	readLimit := limit + 1
	if rangeHeader != "" && fullResponse && resp.ContentLength > limit {
		// 服务端忽略了 Range，但完整响应的长度已知，只读首段。
		readLimit = limit
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, readLimit))
	if err != nil {
		return 0, err
	}
	received := int64(len(data))
	if received > limit {
		return 0, fmt.Errorf("reference video response exceeds %d bytes", limit)
	}
	fileSize := received
	if resp.StatusCode == http.StatusPartialContent {
		fileSize, err = referenceVideoRangeSize(resp.Header.Values("Content-Range"), received)
		if err != nil {
			return 0, err
		}
	} else if len(resp.Header.Values("Content-Range")) != 0 {
		return 0, errors.New("unexpected Content-Range on a full reference video response")
	} else if resp.ContentLength >= 0 {
		fileSize = resp.ContentLength
	}
	if rangeHeader == "" && fileSize != received {
		return 0, errors.New("incomplete reference video download")
	}
	return parseMP4DurationSeconds(data, fileSize)
}

func referenceVideoRangeSize(contentRange []string, received int64) (int64, error) {
	if len(contentRange) != 1 {
		return 0, errors.New("partial reference video response requires a single Content-Range")
	}
	unit, bounds, _ := strings.Cut(contentRange[0], " ")
	interval, rawSize, _ := strings.Cut(bounds, "/")
	rawFirst, rawLast, _ := strings.Cut(interval, "-")
	first, firstErr := strconv.ParseUint(rawFirst, 10, 63)
	last, lastErr := strconv.ParseUint(rawLast, 10, 63)
	size, sizeErr := strconv.ParseUint(rawSize, 10, 63)
	if !strings.EqualFold(unit, "bytes") || firstErr != nil || lastErr != nil || sizeErr != nil ||
		first != 0 || int64(last) != received-1 || int64(size) < received {
		return 0, errors.New("Content-Range does not describe the reference video prefix")
	}
	return int64(size), nil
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

func maxReferenceVideoDownloadBytes() int64 {
	maxMB := constant.MaxFileDownloadMB
	if maxMB <= 0 {
		maxMB = 64
	}
	return int64(maxMB) << 20
}
