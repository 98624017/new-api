package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoPricingSettingsRejectInvalidReplacements(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	const modeKey = "billing_setting.billing_mode"
	const exprKey = "billing_setting.billing_expr"
	const ratioKey = "billing_setting.video_reference_ratio"
	const priceKey = "billing_setting.video_reference_price"
	optionMap := common.OptionMap
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() { common.OptionMap = optionMap })
	withTieredBillingConfig(t, map[string]string{}, map[string]string{})
	prices := ratio_setting.ModelPrice2JSONString()
	overrides := constant.TaskPricePatches
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		constant.TaskPricePatches = overrides
	})
	constant.TaskPricePatches = []string{"per-call"}
	valid := map[string]string{
		modeKey:      `{"video":"video_seconds"}`,
		exprKey:      `{"tiered":"p * 2"}`,
		ratioKey:     `{"video":0,"tiered":3,"per-call":0.5}`,
		"ModelPrice": `{"video":0}`,
	}
	require.NoError(t, model.UpdateOptionsBulk(valid))
	assert.Equal(t, 0.0, billing_setting.GetVideoReferenceRatio("video"))
	assert.Equal(t, 1.0, billing_setting.GetVideoReferenceRatio("tiered"))
	assert.Equal(t, 1.0, billing_setting.GetVideoReferenceRatio("per-call"))

	for _, tc := range []struct{ key, value string }{
		{modeKey, "{"}, {modeKey, "null"}, {modeKey, `{"video":null}`},
		{modeKey, `{"video":"unknown"}`}, {modeKey, `{"per-call":"video_seconds"}`},
		{modeKey, `{"video":"video_reference_price"}`}, {priceKey, `{"video":null}`}, {priceKey, `{"video":-0.5}`},
		{exprKey, `{"tiered":"not_defined"}`}, {exprKey, `{"tiered":"-1"}`},
		{ratioKey, `{"video":null}`}, {ratioKey, `{"video":-1}`}, {ratioKey, `{"video":"0"}`},
		{ratioKey, `{"video":1e999}`}, {ratioKey, `{" ":1}`}, {ratioKey, "null"},
		{"ModelPrice", `{"video":null}`}, {"ModelPrice", `{"video":-0.5}`},
		{"ModelPrice", "null"}, {"billing_setting.unknown", "{}"},
	} {
		t.Run(tc.key+" "+tc.value, func(t *testing.T) {
			body, err := common.Marshal(OptionUpdateRequest{Key: tc.key, Value: tc.value})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(body))
			UpdateOption(ctx)
			var response struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.False(t, response.Success)
			assert.NotEmpty(t, response.Message)
			var stored []model.Option
			require.NoError(t, db.Where(&model.Option{Key: tc.key}).Find(&stored).Error)
			if original, ok := valid[tc.key]; ok {
				require.Len(t, stored, 1)
				assert.Equal(t, original, stored[0].Value)
			} else {
				assert.Empty(t, stored)
			}
			assert.Equal(t, valid, common.OptionMap)
			assert.Equal(t, billing_setting.BillingModeVideoSeconds, billing_setting.GetBillingMode("video"))
			expr, ok := billing_setting.GetBillingExpr("tiered")
			assert.True(t, ok)
			assert.Equal(t, "p * 2", expr)
			price, ok := ratio_setting.GetModelPrice("video", false)
			assert.True(t, ok)
			assert.Zero(t, price)
		})
	}
}

func TestVideoPricingSettingsRequireBothPrices(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	withTieredBillingConfig(t, map[string]string{}, map[string]string{})
	old, prices := common.OptionMap, ratio_setting.ModelPrice2JSONString()
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() {
		common.OptionMap = old
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	options := map[string]string{
		"billing_setting.billing_mode":          `{"movie":"video_reference_price"}`,
		"billing_setting.video_reference_price": `{"movie":0}`,
		"ModelPrice":                            `{"other":1}`,
	}
	require.Error(t, model.UpdateOptionsBulk(options))
	options["ModelPrice"] = `{"movie":0.1}`
	require.NoError(t, model.UpdateOptionsBulk(options))
	price, ok := billing_setting.GetVideoReferencePrice("movie")
	require.True(t, ok)
	assert.Zero(t, price)
}

func TestVideoPricingSettingsAtomicSwitch(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Log{}))
	withTieredBillingConfig(t, map[string]string{}, map[string]string{})
	old, prices := common.OptionMap, ratio_setting.ModelPrice2JSONString()
	overrides, expose := constant.TaskPricePatches, ratio_setting.IsExposeRatioEnabled()
	common.OptionMap = make(map[string]string)
	constant.TaskPricePatches = []string{"fixed"}
	ratio_setting.SetExposeRatioEnabled(true)
	t.Cleanup(func() {
		common.OptionMap, constant.TaskPricePatches = old, overrides
		ratio_setting.SetExposeRatioEnabled(expose)
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	const mode = "billing_setting.billing_mode"
	const ref = "billing_setting.video_reference_price"
	original := map[string]string{
		mode: `{"movie":"video_reference_price"}`, ref: `{"movie":0}`,
		"ModelPrice": `{"movie":0.1,"fixed":2}`,
	}
	require.NoError(t, model.UpdateOptionsBulk(original))
	for _, key := range []string{ref, "ModelPrice"} {
		require.Error(t, model.UpdateOption(key, "{}"))
	}

	save := func(values map[string]string) bool {
		body, err := common.Marshal(values)
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/model_pricing", bytes.NewReader(body))
		UpdateModelPricing(c)
		var response struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
		return response.Success
	}
	assert.False(t, save(map[string]string{
		mode: `{"movie":"video_seconds","fixed":"video_reference_price"}`,
		ref:  `{"fixed":0.15}`, "ModelPrice": `{"fixed":0.1,"movie":0.2}`,
	}))
	assert.False(t, save(map[string]string{"GitHubOAuthEnabled": "true"}))
	assert.False(t, save(map[string]string{"ImageRatio": "{", "ModelPrice": `{"movie":9}`}))
	assert.Equal(t, original, common.OptionMap)
	var rows []model.Option
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, len(original))
	for _, row := range rows {
		assert.Equal(t, original[row.Key], row.Value)
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	GetRatioConfig(c)
	var exported struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &exported))
	assert.Equal(t, "video_reference_price", pricingFields(exported.Data)["billing_mode"]["movie"])
	assert.Equal(t, 0.0, pricingFields(exported.Data)["video_reference_price"]["movie"])
	assert.NotContains(t, exported.Data, "billing_expr")
	assert.True(t, save(map[string]string{mode: `{"movie":"video_seconds"}`, ref: "{}"}))
	assert.Equal(t, "video_seconds", billing_setting.GetBillingMode("movie"))
	assert.Equal(t, "{}", common.OptionMap[ref])
}

func TestVideoSecondsRequiresExactPublicPrice(t *testing.T) {
	const public = "gpt-4-gizmo-video"
	withTieredBillingConfig(t, map[string]string{public: billing_setting.BillingModeVideoSeconds}, map[string]string{})
	prices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-4-gizmo-*":9}`))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: public, UsingGroup: "default"}
	_, err := helper.ModelPriceHelperPerCall(ctx, info)
	require.ErrorContains(t, err, public)

	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-4-gizmo-*":9,"gpt-4-gizmo-video":0.1}`))
	initialQuote, err := helper.ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	assert.Equal(t, 0.1, initialQuote.ModelPrice)
	other, ok := ratio_setting.GetModelPrice("gpt-4-gizmo-other", false)
	require.True(t, ok)
	assert.Equal(t, 9.0, other)

	info.PriceData = initialQuote
	info.TaskRelayInfo = &relaycommon.TaskRelayInfo{VideoSeconds: &relaycommon.VideoSeconds{Generation: 3}}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-4-gizmo-*":20}`))
	retryQuote, err := helper.ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	assert.Equal(t, 0.1, retryQuote.ModelPrice)
}

func TestSyncReportsVideoUnitChangesWithTheirBasePrice(t *testing.T) {
	dual := map[string]string{"movie": "video_reference_price"}
	base := map[string]float64{"movie": 0.1}
	paired := pricingFields(map[string]any{"billing_mode": dual, "model_price": base, "video_reference_price": map[string]float64{"movie": 0.15}})
	quotes := buildDifferences(paired, []pricingSyncSource{
		{name: "complete", data: pricingFields(map[string]any{"billing_mode": dual, "model_price": base, "video_reference_price": map[string]float64{"movie": 0}})},
		{name: "partial", data: pricingFields(map[string]any{"billing_mode": dual, "model_price": map[string]float64{"movie": 0.3}})},
	})
	assert.Equal(t, "video_reference_price", quotes["movie"]["billing_mode"].Upstreams["complete"])
	assert.Equal(t, 0.1, quotes["movie"]["model_price"].Upstreams["complete"])
	assert.Equal(t, 0.0, quotes["movie"]["video_reference_price"].Upstreams["complete"])
	assert.Nil(t, quotes["movie"]["model_price"].Upstreams["partial"])
	assert.Empty(t, buildDifferences(paired, []pricingSyncSource{
		{name: "legacy", data: pricingFields(map[string]any{"model_price": map[string]float64{"movie": 0.2}})},
		{name: "no price", data: pricingFields(map[string]any{"billing_mode": dual, "model_price": base})},
	}))

	local := pricingFields(map[string]any{
		"billing_mode": map[string]string{"video": "video_seconds"},
		"model_price":  map[string]float64{"video": 0.1, "fixed": 0.1},
		"model_ratio":  map[string]float64{"video": 2},
	})
	diff := buildDifferences(local, []pricingSyncSource{
		{name: "per-call", data: pricingFields(map[string]any{"model_price": map[string]float64{"video": 0.1}})},
		{name: "token", data: pricingFields(map[string]any{"model_ratio": map[string]float64{"video": 2}})},
		{name: "per-second", data: pricingFields(map[string]any{
			"billing_mode": map[string]string{"fixed": "video_seconds"},
			"model_price":  map[string]float64{"fixed": 0.1},
		})},
		{name: "partial", data: pricingFields(map[string]any{"completion_ratio": map[string]float64{"video": 3}})},
	})
	assert.Equal(t, "ratio", diff["video"]["billing_mode"].Upstreams["per-call"])
	assert.Equal(t, 0.1, diff["video"]["model_price"].Upstreams["per-call"])
	assert.Equal(t, "ratio", diff["video"]["billing_mode"].Upstreams["token"])
	assert.Equal(t, 2.0, diff["video"]["model_ratio"].Upstreams["token"])
	assert.Nil(t, diff["video"]["billing_mode"].Upstreams["partial"])
	assert.Equal(t, "video_seconds", diff["fixed"]["billing_mode"].Upstreams["per-second"])
	assert.Equal(t, 0.1, diff["fixed"]["model_price"].Upstreams["per-second"])
}
