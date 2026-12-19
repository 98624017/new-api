package billing_setting

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/samber/lo"
)

const (
	BillingModeRatio               = "ratio"
	BillingModeTieredExpr          = "tiered_expr"
	BillingModeVideoSeconds        = "video_seconds"
	BillingModeVideoReferencePrice = "video_reference_price"
	BillingModeField               = "billing_mode"
	BillingExprField               = "billing_expr"
	VideoReferenceRatioField       = "video_reference_ratio"
	VideoReferencePriceField       = "video_reference_price"
)

// BillingSetting is managed by config.GlobalConfig.Register.
type BillingSetting struct {
	BillingMode         map[string]string  `json:"billing_mode"`
	BillingExpr         map[string]string  `json:"billing_expr"`
	VideoReferenceRatio map[string]float64 `json:"video_reference_ratio"`
	VideoReferencePrice map[string]float64 `json:"video_reference_price"`
}

var billingMu sync.RWMutex

var billingSetting = BillingSetting{
	BillingMode:         make(map[string]string),
	BillingExpr:         make(map[string]string),
	VideoReferenceRatio: make(map[string]float64),
	VideoReferencePrice: make(map[string]float64),
}

func init() {
	config.GlobalConfig.Register("billing_setting", &billingSetting)
}

// ---------------------------------------------------------------------------
// Read accessors (hot path, must be fast)
// ---------------------------------------------------------------------------

func GetBillingMode(model string) string {
	billingMu.RLock()
	defer billingMu.RUnlock()
	if mode, ok := billingSetting.BillingMode[model]; ok {
		return mode
	}
	return BillingModeRatio
}

func IsVideoSecondMode(mode string) bool {
	return mode == BillingModeVideoSeconds || mode == BillingModeVideoReferencePrice
}

func GetVideoReferencePrice(model string) (float64, bool) {
	billingMu.RLock()
	defer billingMu.RUnlock()
	price, ok := billingSetting.VideoReferencePrice[model]
	return price, ok && billingSetting.BillingMode[model] == BillingModeVideoReferencePrice
}

func GetVideoReferenceRatio(model string) float64 {
	billingMu.RLock()
	defer billingMu.RUnlock()
	if ratio, ok := billingSetting.VideoReferenceRatio[model]; ok && billingSetting.BillingMode[model] == BillingModeVideoSeconds {
		return ratio
	}
	return 1
}

func GetBillingExpr(model string) (string, bool) {
	billingMu.RLock()
	defer billingMu.RUnlock()
	expr, ok := billingSetting.BillingExpr[model]
	return expr, ok
}

func GetBillingModeCopy() map[string]string {
	billingMu.RLock()
	defer billingMu.RUnlock()
	return lo.Assign(billingSetting.BillingMode)
}

func GetBillingExprCopy() map[string]string {
	billingMu.RLock()
	defer billingMu.RUnlock()
	return lo.Assign(billingSetting.BillingExpr)
}

type OptionUpdate struct {
	field   string
	entries map[string]string
	numbers map[string]float64
}

// ParseOption prepares a replacement map without changing the active settings.
// An option outside the billing namespace has no billing update.
func ParseOption(key, value string) (*OptionUpdate, error) {
	field, ok := strings.CutPrefix(key, "billing_setting.")
	if !ok {
		return nil, nil
	}
	if field == VideoReferenceRatioField || field == VideoReferencePriceField {
		var entries map[string]*float64
		if err := common.UnmarshalJsonStr(value, &entries); err != nil || entries == nil {
			return nil, fmt.Errorf("%s must be a JSON object mapping model IDs to numbers", key)
		}
		numbers := make(map[string]float64, len(entries))
		for model, number := range entries {
			if model == "" || strings.TrimSpace(model) != model || number == nil || *number < 0 {
				return nil, fmt.Errorf("%s requires a model ID and a non-negative number for %q", key, model)
			}
			numbers[model] = *number
		}
		return &OptionUpdate{field: field, numbers: numbers}, nil
	}
	if field != BillingModeField && field != BillingExprField {
		return nil, fmt.Errorf("unknown billing setting %q", key)
	}
	var entries map[string]string
	if err := common.UnmarshalJsonStr(value, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("%s must be a JSON object mapping model IDs to strings", key)
	}
	for model, entry := range entries {
		if strings.TrimSpace(model) == "" || strings.TrimSpace(model) != model {
			return nil, fmt.Errorf("%s contains an invalid model ID %q", key, model)
		}
		if field == BillingModeField {
			switch entry {
			case BillingModeRatio, BillingModeTieredExpr, BillingModeVideoSeconds, BillingModeVideoReferencePrice:
			default:
				return nil, fmt.Errorf("%s: unknown billing mode %q for model %q", key, entry, model)
			}
		} else if strings.TrimSpace(entry) == "" {
			return nil, fmt.Errorf("%s: empty expression for model %q", key, model)
		}
	}
	return &OptionUpdate{field: field, entries: entries}, nil
}

func (u *OptionUpdate) ValidateForSave() error {
	for model, entry := range u.entries {
		if u.field == BillingExprField {
			if err := SmokeTestExpr(entry); err != nil {
				return fmt.Errorf("invalid billing expression for model %q: %w", model, err)
			}
		} else if IsVideoSecondMode(entry) && common.StringsContains(constant.TaskPricePatches, model) {
			return fmt.Errorf("remove model %q from TASK_PRICE_PATCH before enabling video seconds pricing", model)
		}
	}
	return nil
}

func ValidateVideoPrices(base map[string]float64, modes, reference *OptionUpdate) error {
	billingMu.RLock()
	defer billingMu.RUnlock()
	entries := billingSetting.BillingMode
	if modes != nil {
		entries = modes.entries
	}
	prices := billingSetting.VideoReferencePrice
	if reference != nil {
		prices = reference.numbers
	}
	for model, mode := range entries {
		if mode != BillingModeVideoReferencePrice {
			continue
		}
		_, hasBase := base[model]
		_, hasReference := prices[model]
		if !hasBase || !hasReference {
			return fmt.Errorf("model %q requires both video prices per second", model)
		}
	}
	return nil
}

func (u *OptionUpdate) Apply() {
	billingMu.Lock()
	defer billingMu.Unlock()
	switch u.field {
	case BillingModeField:
		billingSetting.BillingMode = u.entries
	case BillingExprField:
		billingSetting.BillingExpr = u.entries
	case VideoReferenceRatioField:
		billingSetting.VideoReferenceRatio = u.numbers
	case VideoReferencePriceField:
		billingSetting.VideoReferencePrice = u.numbers
	}
}

// 公开倍率接口仅补充视频计价信息，不公开管理员保存的计费表达式。
func GetVideoPricingSyncData(base map[string]any) map[string]any {
	billingMu.RLock()
	defer billingMu.RUnlock()
	result := lo.Assign(base)
	modes := make(map[string]string)
	prices := make(map[string]float64)
	for model, mode := range billingSetting.BillingMode {
		if IsVideoSecondMode(mode) {
			modes[model] = mode
		}
		if price, ok := billingSetting.VideoReferencePrice[model]; ok && mode == BillingModeVideoReferencePrice {
			prices[model] = price
		}
	}
	if len(modes) > 0 {
		result[BillingModeField] = modes
	}
	if len(prices) > 0 {
		result[VideoReferencePriceField] = prices
	}
	return result
}

func GetPricingSyncData(base map[string]any) map[string]any {
	result := GetVideoPricingSyncData(base)
	if modes := GetBillingModeCopy(); len(modes) > 0 {
		result[BillingModeField] = modes
	}
	if exprs := GetBillingExprCopy(); len(exprs) > 0 {
		result[BillingExprField] = exprs
	}
	return result
}

// ---------------------------------------------------------------------------
// Smoke test (called externally for validation before save)
// ---------------------------------------------------------------------------

func SmokeTestExpr(exprStr string) error {
	return smokeTestExpr(exprStr)
}

func smokeTestExpr(exprStr string) error {
	vectors := []billingexpr.TokenParams{
		{P: 0, C: 0, Len: 0},
		{P: 1000, C: 1000, Len: 1000},
		{P: 100000, C: 100000, Len: 100000},
		{P: 1000000, C: 1000000, Len: 1000000},
	}
	requests := []billingexpr.RequestInput{
		{},
		{
			Headers: map[string]string{
				"anthropic-beta": "fast-mode-2026-02-01",
			},
			Body: []byte(`{"service_tier":"fast","stream_options":{"include_usage":true},"messages":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21]}`),
		},
	}

	for _, v := range vectors {
		for _, request := range requests {
			result, _, err := billingexpr.RunExprWithRequest(exprStr, v, request)
			if err != nil {
				return fmt.Errorf("vector {p=%g, c=%g}: run failed: %w", v.P, v.C, err)
			}
			if result < 0 || math.IsNaN(result) || math.IsInf(result, 0) {
				return fmt.Errorf("vector {p=%g, c=%g}: invalid charge %g", v.P, v.C, result)
			}
		}
	}
	return nil
}
