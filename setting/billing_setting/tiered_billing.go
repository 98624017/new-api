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
	BillingModeRatio         = "ratio"
	BillingModeTieredExpr    = "tiered_expr"
	BillingModeVideoSeconds  = "video_seconds"
	BillingModeField         = "billing_mode"
	BillingExprField         = "billing_expr"
	VideoReferenceRatioField = "video_reference_ratio"
)

// BillingSetting is managed by config.GlobalConfig.Register.
type BillingSetting struct {
	BillingMode         map[string]string  `json:"billing_mode"`
	BillingExpr         map[string]string  `json:"billing_expr"`
	VideoReferenceRatio map[string]float64 `json:"video_reference_ratio"`
}

var billingMu sync.RWMutex

var billingSetting = BillingSetting{
	BillingMode:         make(map[string]string),
	BillingExpr:         make(map[string]string),
	VideoReferenceRatio: make(map[string]float64),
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
	ratios  map[string]float64
}

// ParseOption prepares a replacement map without changing the active settings.
// An option outside the billing namespace has no billing update.
func ParseOption(key, value string) (*OptionUpdate, error) {
	field, ok := strings.CutPrefix(key, "billing_setting.")
	if !ok {
		return nil, nil
	}
	if field == VideoReferenceRatioField {
		var entries map[string]*float64
		if err := common.UnmarshalJsonStr(value, &entries); err != nil || entries == nil {
			return nil, fmt.Errorf("%s must be a JSON object mapping model IDs to numbers", key)
		}
		ratios := make(map[string]float64, len(entries))
		for model, ratio := range entries {
			if model == "" || strings.TrimSpace(model) != model || ratio == nil || *ratio < 0 {
				return nil, fmt.Errorf("%s requires a model ID and a non-negative ratio for %q", key, model)
			}
			ratios[model] = *ratio
		}
		return &OptionUpdate{field: field, ratios: ratios}, nil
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
			case BillingModeRatio, BillingModeTieredExpr, BillingModeVideoSeconds:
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
		} else if entry == BillingModeVideoSeconds && common.StringsContains(constant.TaskPricePatches, model) {
			return fmt.Errorf("remove model %q from TASK_PRICE_PATCH before enabling video seconds pricing", model)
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
		billingSetting.VideoReferenceRatio = u.ratios
	}
}

func GetPricingSyncData(base map[string]any) map[string]any {
	extra := make(map[string]any, 2)
	if modes := GetBillingModeCopy(); len(modes) > 0 {
		extra[BillingModeField] = modes
	}
	if exprs := GetBillingExprCopy(); len(exprs) > 0 {
		extra[BillingExprField] = exprs
	}
	return lo.Assign(base, extra)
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
