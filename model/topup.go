package model

import (
	"errors"
	"maps"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"

	"gorm.io/gorm"
)

type TopUp struct {
	Id     int   `json:"id"`
	UserId int   `json:"user_id" gorm:"index"`
	Amount int64 `json:"amount"`
	// Exact wallet credit agreed at checkout. NULL keeps pre-upgrade orders
	// on their original provider-specific conversion.
	CreditQuota *int `json:"-" gorm:"type:bigint"`
	// Only needed for purchases that the legacy integer Amount cannot represent.
	// This is for display. Settlement always uses CreditQuota for these rows.
	FractionalUnits *float64 `json:"-"`
	Money           float64  `json:"money"`
	// Stripe's Money holds credited units for older fulfillment nodes. Keep
	// the local-currency checkout price separate so they cannot credit it.
	CheckoutMoney   *float64 `json:"-"`
	TradeNo         string   `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string   `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string   `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	CreateTime      int64    `json:"create_time"`
	CompleteTime    int64    `json:"complete_time"`
	Status          string   `json:"status"`
}

const (
	PaymentMethodStripe       = "stripe"
	PaymentMethodCreem        = "creem"
	PaymentMethodWaffo        = "waffo"
	PaymentMethodWaffoPancake = "waffo_pancake"
	PaymentMethodBalance      = "balance"
)

const (
	PaymentProviderEpay         = "epay"
	PaymentProviderStripe       = "stripe"
	PaymentProviderCreem        = "creem"
	PaymentProviderWaffo        = "waffo"
	PaymentProviderWaffoPancake = "waffo_pancake"
	PaymentProviderBalance      = "balance"
)

var (
	ErrPaymentMethodMismatch = errors.New("payment method mismatch")
	ErrTopUpNotFound         = errors.New("topup not found")
	ErrTopUpStatusInvalid    = errors.New("topup status invalid")
	// The quota errors reach the web console, so they carry message keys.
	ErrInvalidTopUpQuota        error = common.NewMessage("Invalid top-up quota")
	ErrTopUpQuotaLimitExceeded  error = common.NewMessage("Top-up quota limit exceeded")
	ErrWalletQuotaLimitExceeded error = common.NewMessage("Wallet quota limit exceeded")
)

// creditedQuota returns the wallet quota a completed order adds. Without a snapshot, Creem orders
// store the product quota in Amount, Stripe orders store the charged amount
// after the group ratio in Money, and the other providers store purchased
// units in Amount.
//
// Orders created before PaymentProvider existed need care. Stripe and Creem
// both used "ref_" trade numbers, and early Creem orders left PaymentMethod
// empty, so a "ref_" order without a native PaymentMethod is ambiguous and
// fails closed. Legacy epay orders ("USR" trade numbers) could carry any
// PaymentMethod, including "stripe" or "creem", so PaymentMethod only selects
// a native provider for "ref_" orders.
func (topUp *TopUp) creditedQuota() (int, error) {
	if topUp.CreditQuota != nil {
		if *topUp.CreditQuota <= 0 || *topUp.CreditQuota > common.MaxWalletQuota {
			return 0, ErrInvalidTopUpQuota
		}
		return *topUp.CreditQuota, nil
	}
	provider := topUp.PaymentProvider
	if provider == "" && strings.HasPrefix(topUp.TradeNo, "ref_") {
		if topUp.PaymentMethod != PaymentMethodCreem && topUp.PaymentMethod != PaymentMethodStripe {
			return 0, ErrInvalidTopUpQuota
		}
		provider = topUp.PaymentMethod
	}

	quotaPerUnit := common.QuotaPerUnit
	quotaPerUnitValid := quotaPerUnit > 0 && !math.IsInf(quotaPerUnit, 0)
	var amount decimal.Decimal
	switch provider {
	case PaymentProviderCreem:
		if topUp.Amount <= 0 {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromInt(topUp.Amount)
	case PaymentProviderStripe:
		if !quotaPerUnitValid || !(topUp.Money > 0) || math.IsInf(topUp.Money, 0) {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromFloat(quotaPerUnit))
	default:
		if !quotaPerUnitValid || topUp.Amount <= 0 {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(quotaPerUnit))
	}

	quota, err := common.WalletQuotaFromDecimalStrict(amount)
	if err != nil || quota <= 0 {
		return 0, ErrInvalidTopUpQuota
	}
	return quota, nil
}

// PaymentAmount returns the price at checkout, before any Stripe promotion codes.
func (topUp *TopUp) PaymentAmount() float64 {
	if topUp.CheckoutMoney != nil {
		return *topUp.CheckoutMoney
	}
	return topUp.Money
}

func (topUp *TopUp) Insert() error {
	var err error
	err = DB.Create(topUp).Error
	return err
}

func topUpQuotaMaxCurrent(creditedQuota int) (int, error) {
	if creditedQuota <= 0 || creditedQuota > common.MaxWalletQuota {
		return 0, ErrInvalidTopUpQuota
	}
	return common.MaxWalletQuota - creditedQuota, nil
}

// creditTopUpQuota atomically enforces the wallet ceiling while adding quota.
// Keeping the predicate and increment in one UPDATE prevents two
// concurrent callbacks from both passing a separate read/check.
func creditTopUpQuota(tx *gorm.DB, userId int, creditedQuota int, updates map[string]any) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	updateFields := make(map[string]any, len(updates)+1)
	maps.Copy(updateFields, updates)
	updateFields["quota"] = gorm.Expr("quota + ?", creditedQuota)

	result := tx.Model(&User{}).
		Where("id = ? AND quota <= ?", userId, maxCurrentQuota).
		Updates(updateFields)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}

	var count int64
	if err := tx.Model(&User{}).Where("id = ?", userId).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrTopUpQuotaLimitExceeded
}

func (topUp *TopUp) Update() error {
	var err error
	err = DB.Save(topUp).Error
	return err
}

// topUpQueryWindowSeconds 限制充值记录查询的时间窗口（秒）。
const topUpQueryWindowSeconds int64 = 30 * 24 * 60 * 60

// searchTopUpCountHardLimit 搜索充值记录时 COUNT 的安全上限，
// 防止对超大表执行无界 COUNT 触发 DoS。
const searchTopUpCountHardLimit = 10000
