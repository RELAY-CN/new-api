package model

import (
	"errors"
	"strings"
)

var errRetiredPaymentOption = errors.New("online payment settings have been removed")

// retiredPaymentOptionKeys belong to the removed online payment features.
// Rows saved by earlier versions stay in the database but are no longer
// loaded, so their secrets never reach OptionMap or the options API.
var retiredPaymentOptionKeys = map[string]struct{}{
	"PayAddress":            {},
	"CustomCallbackAddress": {},
	"EpayId":                {},
	"EpayKey":               {},
	"MinTopUp":              {},
	"TopupGroupRatio":       {},
	"PayMethods":            {},
}

var retiredPaymentOptionPrefixes = []string{"Stripe", "Creem", "Waffo", "payment_setting."}

func isRetiredPaymentOptionKey(key string) bool {
	if _, ok := retiredPaymentOptionKeys[key]; ok {
		return true
	}
	for _, prefix := range retiredPaymentOptionPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
