package sora

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	commonjson "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testReferenceVideoRangeProbeBytes = 1024 * 1024

func TestSeedanceAssetSkipsVideoBillingRatios(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ratios := estimateBillingForBody(t, `{
		"model": "seedance-asset",
		"prompt": "林春芽",
		"seconds": "10",
		"size": "1792x1024",
		"files": ["https://asset.test/person.jpg"]
	}`)
	if len(ratios) != 0 {
		t.Fatalf("expected no ratios for seedance asset, got %#v", ratios)
	}
}

func TestSeedanceAssetRejectsUnsafeURLs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, imageURL := range []string{
		"http://127.0.0.1/person.jpg",
		"http://[fe80::1%25eth0]/person.jpg",
	} {
		taskErr := validateBody(t, fmt.Sprintf(`{
			"model": "seedance-asset",
			"prompt": "林春芽",
			"input_reference": %q
		}`, imageURL))
		if taskErr == nil {
			t.Fatalf("expected unsafe URL %q to be rejected", imageURL)
		}
		if taskErr.Code != "invalid_request" {
			t.Fatalf("code=%s message=%s", taskErr.Code, taskErr.Message)
		}
	}
}

func TestSeedanceAssetAcceptsFilesURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	taskErr := validateBody(t, `{
		"model": "seedance-asset",
		"prompt": "林春芽",
		"files": ["https://asset.test/person.jpg"]
	}`)
	if taskErr != nil {
		t.Fatalf("ValidateRequestAndSetAction returned error: code=%s message=%s", taskErr.Code, taskErr.Message)
	}
}

func TestDoResponsePreservesAssetFieldsWhenReplacingPublicTaskID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	info := &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{PublicTaskID: "task_public"}}
	adaptor := &TaskAdaptor{}
	resp := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{
			"id":"asset_req_1780830000_abcdef123456",
			"task_id":"asset_req_1780830000_abcdef123456",
			"object":"video",
			"model":"seedance-asset",
			"status":"queued",
			"progress":0,
			"asset_id":"asset-123",
			"metadata":{"seedance":{"asset_id":"asset-123","kind":"asset"}}
		}`)),
	}

	upstreamID, taskData, taskErr := adaptor.DoResponse(c, resp, info)
	if taskErr != nil {
		t.Fatalf("DoResponse taskErr = %v", taskErr)
	}
	if upstreamID != "asset_req_1780830000_abcdef123456" {
		t.Fatalf("upstreamID = %q", upstreamID)
	}
	if !strings.Contains(string(taskData), `"asset_id":"asset-123"`) {
		t.Fatalf("taskData lost asset_id: %s", string(taskData))
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response JSON error = %v body=%s", err, rec.Body.String())
	}
	if out["id"] != "task_public" || out["task_id"] != "task_public" || out["asset_id"] != "asset-123" {
		t.Fatalf("unexpected response: %#v", out)
	}
}

func TestConvertToOpenAIVideoReplacesAssetTaskIDs(t *testing.T) {
	adaptor := &TaskAdaptor{}
	task := &model.Task{
		TaskID: "task_public",
		Data: []byte(`{
			"id":"asset_req_1780830000_abcdef123456",
			"task_id":"asset_req_1780830000_abcdef123456",
			"object":"video",
			"model":"seedance-asset",
			"status":"completed",
			"progress":100,
			"asset_id":"asset-123",
			"metadata":{"seedance":{"asset_id":"asset-123","kind":"asset"}}
		}`),
	}

	body, err := adaptor.ConvertToOpenAIVideo(task)
	if err != nil {
		t.Fatalf("ConvertToOpenAIVideo error = %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("response JSON error = %v body=%s", err, string(body))
	}
	if out["id"] != "task_public" || out["task_id"] != "task_public" || out["asset_id"] != "asset-123" {
		t.Fatalf("unexpected response: %#v", out)
	}
}

func TestConvertToOpenAIVideoNormalizesStoredSuccessWithResultURL(t *testing.T) {
	adaptor := &TaskAdaptor{}
	task := &model.Task{
		TaskID:     "task_public",
		Status:     model.TaskStatusSuccess,
		Progress:   "100%",
		FinishTime: 1780839999,
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://cdn.example.com/result.mp4",
		},
		Data: []byte(`{
			"id":"video_upstream",
			"task_id":"video_upstream",
			"object":"video",
			"model":"seedance",
			"status":"unknown",
			"progress":100,
			"video_url":"https://cdn.example.com/result.mp4"
		}`),
	}

	body, err := adaptor.ConvertToOpenAIVideo(task)
	if err != nil {
		t.Fatalf("ConvertToOpenAIVideo error = %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("response JSON error = %v body=%s", err, string(body))
	}
	if out["id"] != "task_public" || out["task_id"] != "task_public" {
		t.Fatalf("unexpected task ids: %#v", out)
	}
	if out["status"] != dto.VideoStatusCompleted {
		t.Fatalf("expected completed status, got %#v", out["status"])
	}
	if out["progress"] != float64(100) {
		t.Fatalf("expected 100 progress, got %#v", out["progress"])
	}
	if out["completed_at"] != float64(1780839999) {
		t.Fatalf("expected completed_at to follow task finish time, got %#v", out["completed_at"])
	}
	metadata, ok := out["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("expected metadata object, got %#v", out["metadata"])
	}
	if metadata["url"] != "https://cdn.example.com/result.mp4" {
		t.Fatalf("expected result url in metadata, got %#v", metadata)
	}
	if _, ok := out["error"]; ok {
		t.Fatalf("expected success response not to expose error, got %#v", out["error"])
	}
}

func TestParseTaskResultTreatsUnknownOpenAIVideoStatusAsInProgress(t *testing.T) {
	adaptor := &TaskAdaptor{}

	taskInfo, err := adaptor.ParseTaskResult([]byte(`{
		"id": "video_123",
		"object": "video",
		"model": "seedance",
		"status": "unknown",
		"progress": 0
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if taskInfo.Status != model.TaskStatusInProgress {
		t.Fatalf("expected unknown video status to stay in progress, got %s", taskInfo.Status)
	}
}

func TestParseTaskResultTreatsMissingVideoStatusAsInProgress(t *testing.T) {
	adaptor := &TaskAdaptor{}

	taskInfo, err := adaptor.ParseTaskResult([]byte(`{
		"id": "video_123",
		"object": "video",
		"model": "seedance"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if taskInfo.Status != model.TaskStatusInProgress {
		t.Fatalf("expected missing video status to stay in progress, got %s", taskInfo.Status)
	}
}

func TestParseTaskResultTreatsUnknownStatusWithResultURLAsSuccess(t *testing.T) {
	adaptor := &TaskAdaptor{}

	tests := []struct {
		name string
		body string
		url  string
	}{
		{
			name: "top-level video_url",
			body: `{
				"id": "video_123",
				"object": "video",
				"model": "seedance",
				"status": "unknown",
				"video_url": "https://cdn.example.com/result.mp4"
			}`,
			url: "https://cdn.example.com/result.mp4",
		},
		{
			name: "missing status top-level url",
			body: `{
				"url": "https://cdn.example.com/url-only-result.mp4"
			}`,
			url: "https://cdn.example.com/url-only-result.mp4",
		},
		{
			name: "metadata url",
			body: `{
				"id": "video_123",
				"object": "video",
				"model": "seedance",
				"status": "unknown",
				"metadata": {
					"url": "https://cdn.example.com/metadata-result.mp4"
				}
			}`,
			url: "https://cdn.example.com/metadata-result.mp4",
		},
		{
			name: "output video_url object",
			body: `{
				"id": "video_123",
				"object": "video",
				"model": "seedance",
				"status": "unknown",
				"output": {
					"video_url": {
						"url": "https://cdn.example.com/output-result.mp4"
					}
				}
			}`,
			url: "https://cdn.example.com/output-result.mp4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taskInfo, err := adaptor.ParseTaskResult([]byte(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if taskInfo.Status != model.TaskStatusSuccess {
				t.Fatalf("expected unknown status with result url to succeed, got %s", taskInfo.Status)
			}
			if taskInfo.Url != tt.url {
				t.Fatalf("expected result url %q, got %q", tt.url, taskInfo.Url)
			}
		})
	}
}

func TestParseTaskResultDoesNotCompleteUnknownStatusFromProgressOnly(t *testing.T) {
	adaptor := &TaskAdaptor{}

	taskInfo, err := adaptor.ParseTaskResult([]byte(`{
		"id": "video_123",
		"object": "video",
		"model": "seedance",
		"status": "unknown",
		"progress": 100
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if taskInfo.Status != model.TaskStatusInProgress {
		t.Fatalf("expected progress-only unknown status to stay in progress, got %s", taskInfo.Status)
	}
	if taskInfo.Progress == "100%" {
		t.Fatalf("expected progress-only unknown status not to report complete progress")
	}
}

func TestParseTaskResultTreatsMissingStatusVideoErrorAsFailure(t *testing.T) {
	adaptor := &TaskAdaptor{}

	taskInfo, err := adaptor.ParseTaskResult([]byte(`{
		"id": "video_123",
		"object": "video",
		"model": "seedance",
		"error": {
			"message": "upstream rejected video task",
			"code": "invalid_request"
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if taskInfo.Status != model.TaskStatusFailure {
		t.Fatalf("expected missing status video error to fail, got %s", taskInfo.Status)
	}
	if taskInfo.Reason != "upstream rejected video task" {
		t.Fatalf("expected upstream error reason, got %q", taskInfo.Reason)
	}
}

func TestParseTaskResultKeepsErrorPriorityOverResultURL(t *testing.T) {
	adaptor := &TaskAdaptor{}

	taskInfo, err := adaptor.ParseTaskResult([]byte(`{
		"id": "video_123",
		"object": "video",
		"model": "seedance",
		"status": "unknown",
		"video_url": "https://cdn.example.com/result.mp4",
		"error": {
			"message": "upstream failed after rendering",
			"code": "render_failed"
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if taskInfo.Status != model.TaskStatusFailure {
		t.Fatalf("expected explicit error to win over result url, got %s", taskInfo.Status)
	}
	if taskInfo.Url != "" {
		t.Fatalf("expected failed task not to expose result url, got %q", taskInfo.Url)
	}
	if taskInfo.Reason != "upstream failed after rendering" {
		t.Fatalf("expected upstream error reason, got %q", taskInfo.Reason)
	}
}

func TestParseTaskResultKeepsEmptyStatusForUnrecognizedPayload(t *testing.T) {
	adaptor := &TaskAdaptor{}

	taskInfo, err := adaptor.ParseTaskResult([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if taskInfo.Status != "" {
		t.Fatalf("expected unrecognized payload to keep empty status, got %s", taskInfo.Status)
	}
}

func TestEstimateBillingAddsAllReferenceVideoDurationsWhenDurationBillingEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	enableVideoSecondsTestModel(t, "seedance-2.0")
	allowLocalVideoServers(t)

	firstVideoServer := newRangeVideoServer(t, referenceMovieMetadata(t, 6000))
	defer firstVideoServer.Close()
	secondVideoServer := newRangeVideoServer(t, referenceMovieMetadata(t, 3000))
	defer secondVideoServer.Close()

	ratios := estimateBillingForBody(t, referenceVideoRequestBody("seedance-2.0", firstVideoServer.URL, secondVideoServer.URL))
	if ratios["seconds"] != 19 {
		t.Fatalf("expected seconds ratio to include 9s total reference videos, got %#v", ratios)
	}
	if _, ok := ratios["video_input"]; ok {
		t.Fatalf("expected no video_input double-price ratio, got %#v", ratios)
	}
}

func TestReferenceVideoFallsBackToFullDownloadWhenRangeProbeCannotReadDuration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	enableVideoSecondsTestModel(t, "seedance-2.0")
	allowLocalVideoServers(t)

	var rangeRequests int
	var fullRequests int
	videoBytes := append(mp4Box("mdat", make([]byte, testReferenceVideoRangeProbeBytes+64)), referenceMovieMetadata(t, 4000)...)
	videoServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			rangeRequests++
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", testReferenceVideoRangeProbeBytes-1, len(videoBytes)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(videoBytes[:testReferenceVideoRangeProbeBytes])
			return
		}
		fullRequests++
		w.WriteHeader(http.StatusNonAuthoritativeInfo)
		_, _ = w.Write(videoBytes)
	}))
	defer videoServer.Close()

	first := newRangeVideoServer(t, referenceMovieMetadata(t, 2000))
	t.Cleanup(first.Close)
	c := newTaskContext(t, referenceVideoRequestBody("seedance-2.0", first.URL, videoServer.URL, videoServer.URL))
	info := &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}}
	a := &TaskAdaptor{}
	require.Nil(t, validateVideoBillingFixture(c, info, a))
	require.Nil(t, a.PrepareVideoSecondBilling(c, info, billing_setting.BillingModeVideoSeconds)) // channel retry
	assert.Equal(t, float64(20), a.EstimateBilling(c, info)["seconds"])
	assert.Equal(t, []common.ReferenceVideoProbe{
		{Method: common.ReferenceVideoHeaderProbe, DurationSeconds: 2},
		{Method: common.ReferenceVideoFullDownload, DurationSeconds: 4},
		{Method: common.ReferenceVideoFullDownload, DurationSeconds: 4, ReusedFrom: 2},
	}, info.VideoSeconds.ReferenceProbes)
	assert.Equal(t, 1, rangeRequests)
	assert.Equal(t, 1, fullRequests)
}

func TestReferenceVideoProbeHandlesProxyAndPaddedRangeResponses(t *testing.T) {
	allowLocalVideoServers(t)
	file := append(referenceMovieMetadata(t, 2000), mp4Box("mdat", make([]byte, 64))...)
	limit := len(file) - 1
	for _, tc := range []struct {
		name       string
		status     int
		rangeStart string
		body       []byte
		wantError  bool
	}{
		{"203 with known full length", http.StatusNonAuthoritativeInfo, "", file, false},
		{"206 with padded zero start", http.StatusPartialContent, "000", file[:limit], false},
		{"206 with nonzero start", http.StatusPartialContent, "001", file[:limit], true},
		{"206 with malformed start", http.StatusPartialContent, "x", file[:limit], true},
		{"203 with Content-Range", http.StatusNonAuthoritativeInfo, "0", file, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprint(len(tc.body)))
				if tc.rangeStart != "" {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %s-%d/%d", tc.rangeStart, limit-1, len(file)))
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.body)
			}))
			t.Cleanup(srv.Close)
			seconds, err := fetchReferenceVideoDuration(t.Context(), srv.URL, fmt.Sprintf("bytes=0-%d", limit-1), int64(limit))
			if tc.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 2.0, seconds)
		})
	}
}

func TestReferenceVideoVerifiesResponseExtent(t *testing.T) {
	allowLocalVideoServers(t)
	movie := referenceMovieMetadata(t, 2000)
	file := append(movie, mp4Box("mdat", make([]byte, testReferenceVideoRangeProbeBytes))...)
	file = append(file, mp4Box("free")...)
	prefix := file[:testReferenceVideoRangeProbeBytes]
	for _, tc := range []struct {
		name           string
		prefix         []byte
		contentRange   string
		incompleteFull bool
	}{
		{"next box beyond prefix", prefix, fmt.Sprintf("bytes 0-%d/%d", len(prefix)-1, len(file)), false},
		{"missing Content-Range", movie, "", false},
		{"range end disagrees with body", movie, fmt.Sprintf("bytes 0-%d/%d", len(movie), len(file)), false},
		{"incomplete response to full GET", movie, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("Range") != "" {
					if tc.contentRange != "" {
						w.Header().Set("Content-Range", tc.contentRange)
					}
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(tc.prefix)
					return
				}
				if tc.incompleteFull {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(movie)-1, len(file)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(movie)
					return
				}
				_, _ = w.Write(file)
			}))
			t.Cleanup(srv.Close)
			probe, err := detectReferenceVideoDuration(t.Context(), srv.URL)
			assert.EqualValues(t, 2, requests.Load())
			if tc.incompleteFull {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, common.ReferenceVideoProbe{Method: common.ReferenceVideoFullDownload, DurationSeconds: 2}, probe)
		})
	}
}

func TestReferenceVideoDurationClientErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	enableVideoSecondsTestModel(t, "seedance-2.0")
	allowLocalVideoServers(t)
	originalLimit := constant.MaxFileDownloadMB
	constant.MaxFileDownloadMB = 1
	t.Cleanup(func() { constant.MaxFileDownloadMB = originalLimit })

	longVideo := referenceMovieMetadata(t, (common.MaxTaskDurationSeconds+1)*1000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		switch r.URL.Path {
		case "/denied":
			http.Error(w, "private-test-value", http.StatusForbidden)
		case "/large":
			_, _ = w.Write(make([]byte, (1<<20)+1))
		case "/long":
			_, _ = w.Write(longVideo)
		case "/broken":
			panic(http.ErrAbortHandler)
		default:
			_, _ = io.WriteString(w, "not an mp4")
		}
	}))
	t.Cleanup(server.Close)

	const topLevel = `"reference_videos":[%q]`
	const stringItem = `"content":[{"type":"text","text":"p"},{"type":"image_url"},{"type":"video_url","video_url":%q}]`
	const objectItem = `"content":[{"type":"text","text":"p"},{"type":"video_url","video_url":{"url":%q}}]`
	many := strings.Repeat(fmt.Sprintf("%q,", server.URL), 64) + fmt.Sprintf("%q", server.URL)
	for _, tc := range []struct {
		reason, fields, field, hint string
		status                      int
	}{
		{"invalid_url", fmt.Sprintf(stringItem, "ftp://example.test/clip?sign=private-test-value"), "content[2].video_url", "HTTP 或 HTTPS", 0},
		{"http_error", fmt.Sprintf(objectItem, server.URL+"/denied?sign=private-test-value"), "content[1].video_url.url", "HTTP 403", http.StatusForbidden},
		{"download_failed", fmt.Sprintf(topLevel, server.URL+"/broken?sign=private-test-value"), "reference_videos[0]", "更换下载链接", 0},
		{"invalid_video", fmt.Sprintf(topLevel, server.URL+"/bad"), "reference_videos[0]", "MP4 或 MOV", 0},
		{"file_too_large", fmt.Sprintf(topLevel, server.URL+"/large"), "reference_videos[0]", "1 MiB", 0},
		{"duration_too_long", fmt.Sprintf(topLevel, server.URL+"/long"), "reference_videos[0]", "3600 秒", 0},
		{"too_many_videos", `"reference_videos":[` + many + `]`, "reference_videos[64]", "减少", 0},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			c := newTaskContext(t, `{"model":"seedance-2.0","prompt":"p",`+tc.fields+`}`)
			c.Request.Header.Set("Accept-Language", "zh-CN")
			taskErr := validateVideoBillingFixture(c, &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}}, &TaskAdaptor{})
			assertReferenceVideoClientError(t, taskErr, tc.field, tc.reason, tc.hint, tc.status)
		})
	}
}

func TestReferenceVideoDurationTimeoutAndCancellation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	enableVideoSecondsTestModel(t, "seedance-2.0")
	allowLocalVideoServers(t)
	video := newRangeVideoServer(t, referenceMovieMetadata(t, 1000))
	t.Cleanup(video.Close)
	body := referenceVideoRequestBody("seedance-2.0", video.URL+"?sign=private-test-value")

	t.Run("deadline", func(t *testing.T) {
		setReferenceVideoDurationProbeTimeoutForTest(t, 0)
		assertReferenceVideoClientError(t, validateBody(t, body), "content[1].video_url.url", "timeout", "faster download link", 0)
	})
	t.Run("canceled request", func(t *testing.T) {
		c := newTaskContext(t, body)
		ctx, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(ctx)
		taskErr := validateVideoBillingFixture(c, &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}}, &TaskAdaptor{})
		assertReferenceVideoClientError(t, taskErr, "content[1].video_url.url", "canceled", "connection open", 0)
	})
}

func assertReferenceVideoClientError(t *testing.T, taskErr *dto.TaskError, field, reason, hint string, httpStatus int) {
	t.Helper()
	require.NotNil(t, taskErr)
	assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	assert.Equal(t, "reference_video_duration_unavailable", taskErr.Code)
	assert.Contains(t, taskErr.Message, field)
	assert.Contains(t, taskErr.Message, hint)
	body, err := commonjson.Marshal(taskErr)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "private-test-value")
	var response struct {
		Data struct {
			Field      string `json:"field"`
			Reason     string `json:"reason"`
			HTTPStatus int    `json:"http_status"`
		} `json:"data"`
	}
	require.NoError(t, commonjson.Unmarshal(body, &response))
	assert.Equal(t, field, response.Data.Field)
	assert.Equal(t, reason, response.Data.Reason)
	assert.Equal(t, httpStatus, response.Data.HTTPStatus)
}

func TestEstimateBillingDoesNotProbeReferenceVideoForUnconfiguredModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ratios := estimateBillingForBody(t, referenceVideoRequestBody("seedance-2.0"))
	if _, ok := ratios["video_input"]; ok {
		t.Fatalf("expected no video_input ratio without env whitelist, got %#v", ratios)
	}
}

func TestBuildRequestBodyKeepsSeedanceOpenAIVideosFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := `{
		"model": "doubao-seedance-2-0-260128-2",
		"prompt": "p",
		"duration": "4",
		"aspect_ratio": "16:9",
		"files": ["https://cdn.example.com/ref-image.jpg", "https://cdn.example.com/ref-video.mp4"],
		"input_video": ["https://cdn.example.com/ref-video-2.mp4"],
		"audio": ["https://cdn.example.com/ref-audio.mp3"],
		"generate_audio": true,
		"resolution": "480p"
	}`
	c := newTaskContext(t, body)
	info := &common.RelayInfo{
		TaskRelayInfo: &common.TaskRelayInfo{},
		ChannelMeta: &common.ChannelMeta{
			UpstreamModelName: "mapped-seedance-model",
		},
	}
	adaptor := &TaskAdaptor{}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		t.Fatalf("ValidateRequestAndSetAction returned error: code=%s message=%s", taskErr.Code, taskErr.Message)
	}
	reader, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]interface{}
	if err := commonjson.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["model"] != "mapped-seedance-model" {
		t.Fatalf("expected mapped model, got %v", got["model"])
	}
	for _, field := range []string{"files", "input_video", "audio", "aspect_ratio", "generate_audio", "resolution"} {
		if _, ok := got[field]; !ok {
			t.Fatalf("expected sora seedance body to keep %s, got %#v", field, got)
		}
	}
}

func enableVideoSecondsTestModel(t *testing.T, name string) {
	t.Helper()
	require.NoError(t, i18n.Init())
	opts := config.GlobalConfig.ExportAllConfigs()
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(opts)) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": fmt.Sprintf(`{%q:"video_seconds"}`, name),
	}))
}

func TestReferenceVideoSecondsAcrossRequestFormats(t *testing.T) {
	enableVideoSecondsTestModel(t, "custom-public-name")
	allowLocalVideoServers(t)
	video := newRangeVideoServer(t, referenceMovieMetadata(t, 1200))
	t.Cleanup(video.Close)
	second := newRangeVideoServer(t, referenceMovieMetadata(t, 2200))
	t.Cleanup(second.Close)
	for _, fields := range []string{
		fmt.Sprintf(`"prompt":"p","reference_videos":[%q,%q]`, video.URL, second.URL),
		fmt.Sprintf(`"content":[{"type":" text ","text":"p"},{"type":" video_url ","video_url":{"url":%q}},{"type":"\ufeffvideo_url","video_url":{"url":%q}}]`, video.URL, second.URL),
	} {
		c := newTaskContext(t, fmt.Sprintf(`{"model":"custom-public-name","duration":3,%s}`, fields))
		info := &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}, ChannelMeta: &common.ChannelMeta{UpstreamModelName: "mapped-upstream"}}
		a := &TaskAdaptor{}
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Nil(t, a.PrepareVideoSecondBilling(c, info, billing_setting.BillingModeVideoSeconds))
		ratio := 1.0
		assert.Equal(t, &common.VideoSeconds{Generation: 3, Reference: 5, ReferenceRatio: &ratio, ReferenceProbes: []common.ReferenceVideoProbe{
			{Method: common.ReferenceVideoHeaderProbe, DurationSeconds: 1.2},
			{Method: common.ReferenceVideoHeaderProbe, DurationSeconds: 2.2},
		}}, info.VideoSeconds)
		assert.Equal(t, map[string]float64{"seconds": 8}, a.EstimateBilling(c, info))
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var forwarded map[string]any
		require.NoError(t, commonjson.DecodeJson(reader, &forwarded))
		assert.Equal(t, float64(3), forwarded["duration"])
		assert.Equal(t, "mapped-upstream", forwarded["model"])
		if strings.Contains(fields, `"content"`) {
			assert.Equal(t, []any{
				map[string]any{"type": "text", "text": "p"},
				map[string]any{"type": "video_url", "video_url": map[string]any{"url": video.URL}},
				map[string]any{"type": "video_url", "video_url": map[string]any{"url": second.URL}},
			}, forwarded["content"])
		}
	}
}

func TestReferenceVideoRatioFrozenOnRetry(t *testing.T) {
	enableVideoSecondsTestModel(t, "movie")
	allowLocalVideoServers(t)
	video := newRangeVideoServer(t, referenceMovieMetadata(t, 1200))
	t.Cleanup(video.Close)
	for _, tc := range []struct{ ratio, want float64 }{{0, 3}, {0.25, 3.5}, {1.5, 6}} {
		const key = "billing_setting.video_reference_ratio"
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: fmt.Sprintf(`{"movie":%g}`, tc.ratio)}))
		c := newTaskContext(t, fmt.Sprintf(`{"model":"movie","prompt":"p","duration":3,"reference_videos":[%q]}`, video.URL))
		info := &common.RelayInfo{OriginModelName: "movie", TaskRelayInfo: &common.TaskRelayInfo{}}
		a := &TaskAdaptor{}
		require.Nil(t, validateVideoBillingFixture(c, info, a))
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: `{"movie":9}`}))
		require.Nil(t, a.PrepareVideoSecondBilling(c, info, billing_setting.BillingModeVideoSeconds))
		assert.Equal(t, tc.want, a.EstimateBilling(c, info)["seconds"])
		assert.Equal(t, 2, info.VideoSeconds.Reference)
	}
}

func TestReferenceVideoSecondsGenerationAndInputContract(t *testing.T) {
	enableVideoSecondsTestModel(t, "arbitrary")
	for _, tc := range []struct {
		fields string
		want   int
		code   string
	}{
		{`"reference_videos":[]`, 4, ""},
		{`"seconds":3,"duration":"3"`, 3, ""},
		{`"seconds":"3","content":[{"type":"audio_url"},{"type":"image_url"}]`, 3, ""},
		{`"seconds":3,"duration":4`, 0, "invalid_seconds"},
		{`"duration":1.5`, 0, "invalid_seconds"},
		{`"duration":3,"input_video":["video.mp4"]`, 0, "invalid_reference_videos"},
		{`"content":[{"type":"text","text":"p"}],"reference_videos":[]`, 0, "invalid_reference_videos"},
		{`"reference_videos":[""]`, 0, "reference_video_duration_unavailable"},
	} {
		t.Run(tc.fields, func(t *testing.T) {
			c := newTaskContext(t, fmt.Sprintf(`{"model":"arbitrary","prompt":"p",%s}`, tc.fields))
			info := &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}, ChannelMeta: &common.ChannelMeta{}}
			a := &TaskAdaptor{}
			err := validateVideoBillingFixture(c, info, a)
			if tc.code != "" {
				require.NotNil(t, err)
				assert.Equal(t, tc.code, err.Code)
				return
			}
			require.Nil(t, err)
			assert.Equal(t, float64(tc.want), info.VideoSeconds.Total())
			body, buildErr := a.BuildRequestBody(c, info)
			require.NoError(t, buildErr)
			var forwarded map[string]any
			require.NoError(t, commonjson.DecodeJson(body, &forwarded))
			assert.Equal(t, float64(tc.want), forwarded["duration"])
			assert.NotContains(t, forwarded, "seconds")
		})
	}
}

func estimateBillingForBody(t *testing.T, body string) map[string]float64 {
	t.Helper()
	c := newTaskContext(t, body)
	info := &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, validateVideoBillingFixture(c, info, adaptor))
	return adaptor.EstimateBilling(c, info)
}

func validateBody(t *testing.T, body string) *dto.TaskError {
	t.Helper()
	c := newTaskContext(t, body)
	info := &common.RelayInfo{TaskRelayInfo: &common.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	return validateVideoBillingFixture(c, info, adaptor)
}

func validateVideoBillingFixture(c *gin.Context, info *common.RelayInfo, adaptor *TaskAdaptor) *dto.TaskError {
	if err := adaptor.ValidateRequestAndSetAction(c, info); err != nil {
		return err
	}
	req, _ := common.GetTaskRequest(c)
	if mode := billing_setting.GetBillingMode(req.Model); billing_setting.IsVideoSecondMode(mode) {
		return adaptor.PrepareVideoSecondBilling(c, info, mode)
	}
	return nil
}

func newTaskContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	return c
}

func allowLocalVideoServers(t *testing.T) {
	t.Helper()
	fetchSetting := system_setting.GetFetchSetting()
	original := *fetchSetting
	fetchSetting.EnableSSRFProtection = false
	service.InitHttpClient()
	t.Cleanup(func() {
		*fetchSetting = original
	})
}

func setReferenceVideoDurationProbeTimeoutForTest(t *testing.T, timeout time.Duration) {
	t.Helper()
	original := referenceVideoDurationProbeTimeout
	referenceVideoDurationProbeTimeout = timeout
	t.Cleanup(func() {
		referenceVideoDurationProbeTimeout = original
	})
}

func referenceVideoRequestBody(modelName string, videoURLs ...string) string {
	if len(videoURLs) == 0 {
		videoURLs = []string{"https://example.com/reference.mp4"}
	}
	var items strings.Builder
	for _, videoURL := range videoURLs {
		items.WriteString(`,
			{
				"type": "video_url",
				"role": "reference_video",
				"video_url": {"url": "` + videoURL + `"}
			}`)
	}
	return `{
		"model": "` + modelName + `",
		"duration": 10,
		"generate_audio": true,
		"ratio": "16:9",
		"prompt": "placeholder",
		"content": [
			{"type": "text", "text": "keep identity"}` + items.String() + `
		]
	}`
}

func newRangeVideoServer(t *testing.T, videoBytes []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(videoBytes)-1, len(videoBytes)))
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write(videoBytes)
	}))
}
