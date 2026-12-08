package sora

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func (a *TaskAdaptor) PrepareVideoSecondBilling(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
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
	urls, err := referenceVideoURLs(body, req.Content)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_reference_videos", http.StatusBadRequest)
	}
	measured, err := measureVideoSeconds(c.Request.Context(), seconds, urls)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "reference_video_duration_unavailable", http.StatusBadRequest)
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

func referenceVideoURLs(body map[string]any, content []map[string]any) ([]string, error) {
	for _, key := range []string{"media", "referenceVideos", "reference_video", "video_url", "input_video", "files"} {
		if _, exists := body[key]; exists {
			return nil, fmt.Errorf("use reference_videos or content instead of %s for video second pricing", key)
		}
	}
	var urls []string
	if raw, exists := body["reference_videos"]; exists {
		if len(content) != 0 {
			return nil, fmt.Errorf("use either reference_videos or content")
		}
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("reference_videos must be an array of URLs")
		}
		for _, item := range items {
			url, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("reference_videos must contain URL strings")
			}
			urls = append(urls, url)
		}
		return urls, nil
	}
	for _, item := range content {
		if item["type"] != "video_url" {
			continue
		}
		url, err := referenceVideoURLFromItem(item)
		if err != nil {
			return nil, err
		}
		urls = append(urls, url)
	}
	return urls, nil
}
