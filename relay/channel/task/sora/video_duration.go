package sora

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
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

var (
	referenceVideoDurationProbeTimeout = 45 * time.Second
	errReferenceVideoDownloadTooLarge  = errors.New("reference video download exceeds byte limit")
)

type referenceVideoHTTPStatus int

func (s referenceVideoHTTPStatus) Error() string {
	return fmt.Sprintf("reference video download returned HTTP %d", s)
}

type referenceVideoProblem struct {
	Field      string `json:"field"`
	Reason     string `json:"reason"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

// 对客只返回已知原因。网络错误可能含素材签名 URL 或代理地址。
func referenceVideoProbeProblem(field string, err error) *referenceVideoProblem {
	problem := &referenceVideoProblem{Field: field}
	var status referenceVideoHTTPStatus
	var networkErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		problem.Reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout()):
		problem.Reason = "timeout"
	case errors.As(err, &status):
		problem.Reason = "http_error"
		problem.HTTPStatus = int(status)
	case errors.Is(err, errReferenceVideoDownloadTooLarge):
		problem.Reason = "file_too_large"
	case errors.Is(err, errReferenceVideoTooLong):
		problem.Reason = "duration_too_long"
	case errors.Is(err, errUnverifiedVideoTiming):
		problem.Reason = "invalid_video"
	default:
		problem.Reason = "download_failed"
	}
	return problem
}

func measureVideoSeconds(ctx context.Context, generation int, references []referenceVideo, byPresence bool) (*relaycommon.VideoSeconds, *referenceVideoProblem) {
	if len(references) > maxReferenceVideos {
		return nil, &referenceVideoProblem{Field: references[maxReferenceVideos].field, Reason: "too_many_videos"}
	}
	for _, ref := range references {
		raw := strings.TrimSpace(ref.url)
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return nil, &referenceVideoProblem{Field: ref.field, Reason: "invalid_url"}
		}
	}
	result := &relaycommon.VideoSeconds{Generation: generation}
	if byPresence {
		hasReference := len(references) > 0
		result.HasReference = &hasReference
		return result, nil
	}
	ctx, cancel := context.WithTimeout(ctx, referenceVideoDurationProbeTimeout)
	defer cancel()
	firstIndex := make(map[string]int, len(references))
	for i, ref := range references {
		raw := strings.TrimSpace(ref.url)
		var probe relaycommon.ReferenceVideoProbe
		if first, ok := firstIndex[raw]; ok {
			probe = result.ReferenceProbes[first]
			probe.ReusedFrom = first + 1
		} else {
			var err error
			probe, err = detectReferenceVideoDuration(ctx, raw)
			switch {
			case ctx.Err() != nil:
				err = ctx.Err()
			case err == nil && probe.DurationSeconds > relaycommon.MaxTaskDurationSeconds:
				err = errReferenceVideoTooLong
			case err == nil && !(probe.DurationSeconds > 0):
				err = errUnverifiedVideoTiming
			}
			if err != nil {
				return nil, referenceVideoProbeProblem(ref.field, err)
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
		return 0, referenceVideoHTTPStatus(resp.StatusCode)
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
		return 0, errReferenceVideoDownloadTooLarge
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
	seconds, err := parseMP4DurationSeconds(data, fileSize)
	if rangeHeader == "" && errors.Is(err, io.ErrUnexpectedEOF) {
		// 完整响应也缺少索引字节，重导出素材才有机会修复。
		return 0, errUnverifiedVideoTiming
	}
	return seconds, err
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
