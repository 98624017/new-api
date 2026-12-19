package sora

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func (a *TaskAdaptor) PrepareVideoSecondBilling(c *gin.Context, info *relaycommon.RelayInfo, mode string) *dto.TaskError {
	if info.VideoSeconds != nil {
		return nil
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if req.Model == seedanceAssetModel {
		return service.TaskErrorWrapperLocal(fmt.Errorf("asset tasks do not generate video"), "invalid_video_pricing", http.StatusBadRequest)
	}
	var body map[string]any
	if c.ContentType() != "application/json" || common.UnmarshalBodyReusable(c, &body) != nil {
		return service.TaskErrorWrapperLocal(fmt.Errorf("video second pricing requires a JSON video request"), "invalid_request", http.StatusBadRequest)
	}
	seconds, err := generationSeconds(body)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_seconds", http.StatusBadRequest)
	}
	references, err := referenceVideos(body, req.Content)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_reference_videos", http.StatusBadRequest)
	}
	byPresence := mode == billing_setting.BillingModeVideoReferencePrice
	var ratio float64
	if !byPresence {
		ratio = billing_setting.GetVideoReferenceRatio(info.OriginModelName)
	}
	measured, problem := measureVideoSeconds(c.Request.Context(), seconds, references, byPresence)
	if problem != nil {
		if byPresence {
			return service.TaskErrorWrapperLocal(fmt.Errorf("invalid reference video at %s: %s", problem.Field, problem.Reason), "invalid_reference_videos", http.StatusBadRequest)
		}
		message := i18n.T(c, "reference_video."+problem.Reason, map[string]any{
			"Field":      problem.Field,
			"Status":     problem.HTTPStatus,
			"MaxMiB":     maxReferenceVideoDownloadBytes() >> 20,
			"MaxSeconds": relaycommon.MaxTaskDurationSeconds,
			"MaxVideos":  maxReferenceVideos,
		})
		taskErr := service.TaskErrorWrapperLocal(errors.New(message), "reference_video_duration_unavailable", http.StatusBadRequest)
		taskErr.Data = problem
		return taskErr
	}
	if !byPresence {
		measured.ReferenceRatio = &ratio
	}
	if total := measured.Total(); total <= 0 || math.IsInf(total, 0) || math.IsNaN(total) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("invalid weighted video duration"), "invalid_video_pricing", http.StatusBadRequest)
	}
	info.VideoSeconds = measured
	return nil
}

func generationSeconds(body map[string]any) (int, error) {
	seconds := 0
	for _, key := range []string{"duration", "seconds"} {
		raw, exists := body[key]
		if !exists {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw)))
		if err != nil || n < 1 || n > relaycommon.MaxTaskDurationSeconds {
			return 0, fmt.Errorf("%s must be an integer between 1 and %d", key, relaycommon.MaxTaskDurationSeconds)
		}
		if seconds != 0 && n != seconds {
			return 0, fmt.Errorf("duration and seconds must match")
		}
		seconds = n
	}
	if seconds == 0 {
		seconds = 4
	}
	return seconds, nil
}

type referenceVideo struct {
	field string
	url   string
}

func referenceVideos(body map[string]any, content []map[string]any) ([]referenceVideo, error) {
	for _, key := range []string{"media", "referenceVideos", "reference_video", "video_url", "input_video", "files"} {
		if _, exists := body[key]; exists {
			return nil, fmt.Errorf("use reference_videos or content instead of %s for video second pricing", key)
		}
	}
	var references []referenceVideo
	if raw, exists := body["reference_videos"]; exists {
		if len(content) != 0 {
			return nil, fmt.Errorf("use either reference_videos or content")
		}
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("reference_videos must be an array of URLs")
		}
		for i, item := range items {
			field := fmt.Sprintf("reference_videos[%d]", i)
			url, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be a URL string", field)
			}
			references = append(references, referenceVideo{field: field, url: url})
		}
		return references, nil
	}
	for i, item := range content {
		kind, ok := item["type"].(string)
		if !ok || kind == "" {
			return nil, fmt.Errorf("content[%d].type must be a non-empty string", i)
		}
		if kind != "video_url" {
			if _, exists := item["video_url"]; exists {
				return nil, fmt.Errorf("content[%d].video_url requires type video_url", i)
			}
			continue
		}
		field := fmt.Sprintf("content[%d].video_url", i)
		value := item["video_url"]
		if obj, ok := value.(map[string]any); ok {
			field += ".url"
			value = obj["url"]
		}
		url, ok := value.(string)
		if !ok || strings.TrimSpace(url) == "" {
			return nil, fmt.Errorf("%s must contain a video URL", field)
		}
		references = append(references, referenceVideo{field: field, url: url})
	}
	return references, nil
}
