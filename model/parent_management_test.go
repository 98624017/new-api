package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParentEntranceAuditFitsLongOrigins(t *testing.T) {
	setupParentLedger(t)
	for _, length := range []int{112, 113, 191, 192} {
		origin := "https://" + strings.Repeat("a", 46) + "." + strings.Repeat("b", 44) + "."
		if length >= 191 {
			origin += strings.Repeat("c", 60) + "."
		}
		origin += strings.Repeat("d", length-len(origin)-len(".test")) + ".test"
		t.Setenv("PARENT_MANAGE_ORIGIN", origin)
		entry := ParentEntrance{Origin: origin, Audience: "manager", ServiceID: "test", Enabled: true}
		if length > 191 {
			require.ErrorIs(t, SetParentEntrance(7, entry), ErrParentInvalid)
			continue
		}
		require.NoError(t, SetParentEntrance(7, entry))
		var saved ParentEntrance
		require.NoError(t, DB.Where("origin = ?", origin).First(&saved).Error)
		assert.True(t, saved.Enabled)
		var audit ParentAudit
		require.NoError(t, DB.Where("action = ?", "parent.entrance").Last(&audit).Error)
		assert.LessOrEqual(t, len(audit.Target), 128)
		assert.Contains(t, audit.Target, "enabled=true v1")
		if length == 112 {
			assert.Contains(t, audit.Target, origin)
		} else {
			assert.Contains(t, audit.Target, parentAccessDigest(origin))
		}
	}
}

func TestParentUnavailableRateAllowsKeyProtection(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	item := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0]
	original := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = original })
	common.QuotaPerUnit = 500000.5
	require.Empty(t, ParentRateVersion())
	for _, action := range []string{"issue_code", "issue_key", "add"} {
		_, err := PrepareParentOrder(p, ParentOrderInput{Action: action, RequestID: common.GetUUID(), Items: []ParentOrderLine{{Points: "60"}}})
		require.ErrorIs(t, err, ErrParentRate)
	}
	line := ParentOrderLine{TokenID: item.TokenID}
	ledgerOrder(t, p, "archive", line)
	ledgerOrder(t, p, "unarchive", line)
	ledgerOrder(t, p, "pause", line)
	ledgerOrder(t, p, "resume", line)
	reset := ledgerOrder(t, p, "reset", ParentOrderLine{TokenID: item.TokenID, ConfigVersion: item.ConfigVersion})
	assert.NotEqual(t, item.ConfigVersion, reset.Items[0].ConfigVersion)
	a, err := UpdateParentAccount(7, ParentChange{ParentID: p.ParentID, Version: p.Version, Frozen: true,
		ParentProfile: ParentProfile{Name: "Frozen", Email: "billing-1@example.test", MaxBatch: 10}})
	require.NoError(t, err)
	root, err := ParentRootPrincipal(7, "root-session", a.ID, a.Version)
	require.NoError(t, err)
	ledgerOrder(t, root, "pause", line)
	assert.Equal(t, "paused", ledgerKey(t, item.TokenID).ManagedStatus)
	_, err = PrepareParentOrder(root, ParentOrderInput{Action: "resume", RequestID: common.GetUUID(), Items: []ParentOrderLine{line}})
	require.ErrorIs(t, err, ErrParentFrozen)
	assertLedgerBalances(t, p, 500000, 500000, 0)
}

func TestParentDeliveryReadFailureCanRetry(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "180")
	fault := errors.New("injected storage failure")
	var failTable string
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:delivery_read", func(tx *gorm.DB) {
		if failTable != "" && tx.Statement.Table == failTable {
			tx.AddError(fault)
		}
	}))
	for _, tc := range []struct{ action, table string }{
		{"issue_key", "tokens"}, {"issue_code", "redemptions"}, {"issue_code", "parent_deliveries"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			order := ledgerOrder(t, p, tc.action, ParentOrderLine{Points: "60"})
			item := order.Items[0]
			in := ParentExtraction{OrderID: order.OrderID, ItemIDs: []int{item.ID}}
			failTable = tc.table
			secrets, err := ExtractParentOrder(p, in)
			failTable = ""
			require.ErrorIs(t, err, fault)
			require.Empty(t, secrets)
			var saved ParentOrderItem
			require.NoError(t, DB.First(&saved, item.ID).Error)
			assert.Zero(t, saved.ExtractedAt)
			if item.CodeID > 0 {
				var code Redemption
				require.NoError(t, DB.First(&code, item.CodeID).Error)
				assert.Zero(t, code.ExtractedAt)
			}
			secrets, err = ExtractParentOrder(p, in)
			require.NoError(t, err)
			require.Len(t, secrets, 1)
			assert.NotEmpty(t, secrets[0].Secret)
		})
	}
}
