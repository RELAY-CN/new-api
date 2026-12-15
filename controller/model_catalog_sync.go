package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

type modelCatalogSyncHandler struct{}

func (modelCatalogSyncHandler) Type() string    { return model.SystemTaskTypeModelCatalogSync }
func (modelCatalogSyncHandler) NewPayload() any { return nil }
func (modelCatalogSyncHandler) Interval() time.Duration {
	return time.Duration(operation_setting.GetSystemTaskSetting().ModelSyncIntervalHours) * time.Hour
}
func (h modelCatalogSyncHandler) Enabled() bool { return h.Interval() > 0 }

func (h modelCatalogSyncHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	result, err := syncModelCatalog(ctx)
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runnerID, status, result, err)
}

func syncModelCatalog(ctx context.Context) (map[string]int, error) {
	if !(modelCatalogSyncHandler{}).Enabled() {
		return nil, nil
	}
	names, err := model.EnabledModelNames(model.DB.WithContext(ctx))
	if err != nil || len(names) == 0 {
		return nil, err
	}
	_, catalog, vendors, err := fetchMetadataCatalog(ctx, "")
	if err != nil {
		return nil, err
	}
	// 价格固定使用官方来源，不能随自定义资料镜像改变。
	ctx, cancel := context.WithTimeout(ctx, time.Duration(common.GetEnvOrDefault("SYNC_HTTP_TIMEOUT_SECONDS", 15))*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, officialRatioPresetBaseURL+"/llm-metadata/api/newapi/ratio_config-v1-base.json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := getHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("official pricing preset: %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRatioConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxRatioConfigBytes {
		return nil, errors.New("official pricing preset exceeds size limit")
	}
	var preset struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := common.Unmarshal(raw, &preset); err != nil {
		return nil, err
	}
	if !preset.Success || len(preset.Data) == 0 {
		return nil, errors.New("invalid official pricing preset")
	}
	return applyModelCatalog(ctx, names, catalog, vendors, effectivePricingSyncData(preset.Data))
}

func applyModelCatalog(ctx context.Context, names []string, catalog map[string]model.MetadataValues, vendors map[string]model.Vendor, prices map[string]any) (map[string]int, error) {
	locals, localVendors, err := model.GetMetadataSyncState(model.DB.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	fields := map[string]string{
		"model_price": "ModelPrice", "model_ratio": "ModelRatio", "completion_ratio": "CompletionRatio",
		"cache_ratio": "CacheRatio", "create_cache_ratio": "CreateCacheRatio", "image_ratio": "ImageRatio",
		"audio_ratio": "AudioRatio", "audio_completion_ratio": "AudioCompletionRatio",
		"billing_mode": "billing_setting.billing_mode", "billing_expr": "billing_setting.billing_expr",
	}
	var creates []model.MetadataSyncUpdate
	presets := make(map[string]model.PricingValues)
	for _, name := range names {
		if up, ok := catalog[name]; ok && locals[name] == nil {
			creates = append(creates, model.MetadataSyncUpdate{
				MetadataSyncSelection: model.MetadataSyncSelection{
					ModelName: name, Create: true,
					RecordVersion: model.MetadataRecordVersion(nil, nil, model.FindMetadataVendor(localVendors, up.Vendor)),
				},
				Values: up,
			})
		}
		price := model.PricingValues{}
		for field, value := range modelPricingSyncValues(prices, name) {
			price[fields[field]] = value
		}
		if len(price) > 0 {
			presets[name] = price
		}
	}
	result := map[string]int{"created_models": 0, "priced_models": 0}
	if ctx.Err() != nil || !(modelCatalogSyncHandler{}).Enabled() {
		return result, ctx.Err()
	}
	if len(creates) > 0 {
		created, err := model.ApplyMetadataSync(creates, vendors)
		if err != nil {
			return result, err
		}
		result["created_models"] = len(created.CreatedModels)
	}
	if ctx.Err() != nil || !(modelCatalogSyncHandler{}).Enabled() {
		return result, ctx.Err()
	}
	result["priced_models"], err = model.FillMissingModelPricing(presets)
	return result, err
}
