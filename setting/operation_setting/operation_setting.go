package operation_setting

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

var DemoSiteEnabled = false
var SelfUseModeEnabled = true

type ConcurrencySetting struct {
	GlobalCapacity int `json:"global_capacity"`
}

const GlobalConcurrencyCapacityOptionKey = "concurrency_setting.global_capacity"

var concurrencySetting = ConcurrencySetting{}

func init() {
	config.GlobalConfig.Register("concurrency_setting", &concurrencySetting)
}

func GetConcurrencySetting() *ConcurrencySetting {
	return &concurrencySetting
}

func ValidateGlobalConcurrencyCapacity(value string) error {
	capacity, err := strconv.Atoi(value)
	if err != nil || capacity < 0 {
		return fmt.Errorf("global concurrency capacity must be a non-negative integer")
	}
	return nil
}

var AutomaticDisableKeywords = []string{
	"Your credit balance is too low",
	"This organization has been disabled.",
	"You exceeded your current quota",
	"Permission denied",
	"The security token included in the request is invalid",
	"Operation not allowed",
	"Your account is not authorized",
}

func AutomaticDisableKeywordsToString() string {
	return strings.Join(AutomaticDisableKeywords, "\n")
}

func AutomaticDisableKeywordsFromString(s string) {
	AutomaticDisableKeywords = []string{}
	ak := strings.SplitSeq(s, "\n")
	for k := range ak {
		k = strings.TrimSpace(k)
		k = strings.ToLower(k)
		if k != "" {
			AutomaticDisableKeywords = append(AutomaticDisableKeywords, k)
		}
	}
}
