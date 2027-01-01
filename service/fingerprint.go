/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package service

import (
	"context"
	"math"
	"sync/atomic"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/QuantumNous/new-api/common"
	"golang.org/x/sync/singleflight"
)

var (
	fingerprintDetector atomic.Pointer[lmfpd.Detector]
	fingerprintLoad     singleflight.Group
)

// FingerprintResult 仅公开校准后的首选候选和独立小测的正确率，缺考与零分分开表示。
type FingerprintResult struct {
	Candidate         string   `json:"candidate"`
	Probability       float64  `json:"probability"`
	ReasoningAccuracy *float64 `json:"reasoning_accuracy,omitempty"`
}

// 指纹置信度衡量候选相似性。另用同一组客观题比较各分组的推理表现。
const reasoningQuiz = `Answer these five questions. Return only a JSON array of five integers in order.
1. A bat and a ball cost 110 cents together. The bat costs 100 cents more than the ball. How many cents does the ball cost?
2. A tank is filled in 6 hours by one pipe and in 3 hours by another. How many hours do they take together?
3. How many distinct arrangements of the letters of LEVEL are possible?
4. In a drawer with socks of 3 colors, how many socks must you draw without looking to guarantee 3 of one color?
5. What is the smallest positive integer that leaves remainder 2 when divided by 5 and remainder 3 when divided by 7?`

func reasoningAccuracy(reply string) *float64 {
	want := [...]int{5, 2, 30, 7, 17}
	var answers []*int
	if err := common.UnmarshalJsonStr(reply, &answers); err != nil || len(answers) != len(want) {
		return nil
	}
	correct := 0
	for i, answer := range answers {
		if answer == nil {
			return nil
		}
		if *answer == want[i] {
			correct++
		}
	}
	accuracy := float64(correct) / float64(len(want))
	return &accuracy
}

// DetectFingerprint 由调用方通过渠道适配器采样，Dubias 只在本机分析三条完整回复。
func DetectFingerprint(ctx context.Context, sample func(context.Context, string) (string, error)) (*FingerprintResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	detector, err := loadFingerprintDetector(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, common.NewMessage("Failed to load the Dubias reference data.")
	}
	challenges, err := lmfpd.GenerateChallenges(3)
	if err != nil {
		return nil, err
	}
	outputs := make([]lmfpd.Output, len(challenges))
	for i, challenge := range challenges {
		reply, err := sample(ctx, challenge.Prompt)
		if err != nil {
			return nil, err
		}
		outputs[i] = lmfpd.Output{Text: reply, ExpectedCount: challenge.ExpectedCount}
	}
	analysis, err := detector.Analyze(outputs, true)
	if err != nil {
		return nil, err
	}
	if analysis.ProbabilityStatus != "reference_calibrated" || analysis.Probability == nil {
		return nil, common.NewMessage("No fingerprint analysis available.")
	}
	probability := *analysis.Probability
	candidate := analysis.PredictionName
	if candidate == "" {
		candidate = analysis.Prediction
	}
	if candidate == "" || math.IsNaN(probability) || probability < 0 || probability > 1 {
		return nil, common.NewMessage("No fingerprint analysis available.")
	}
	result := &FingerprintResult{Candidate: candidate, Probability: probability}
	reply, err := sample(ctx, reasoningQuiz)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// 小测独立于指纹，保留已校准的结果并将小测显示为不可用。
		common.SysError(common.LogText("fingerprint reasoning quiz failed: %v", err))
		return result, nil
	}
	result.ReasoningAccuracy = reasoningAccuracy(reply)
	return result, nil
}

func loadFingerprintDetector(ctx context.Context) (*lmfpd.Detector, error) {
	if detector := fingerprintDetector.Load(); detector != nil {
		return detector, nil
	}

	result := fingerprintLoad.DoChan("reference-data", func() (any, error) {
		if detector := fingerprintDetector.Load(); detector != nil {
			return detector, nil
		}
		// 多个渠道共享首次加载，首个请求取消时其他等待者仍可使用参考库。
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		detector, err := lmfpd.Load(loadCtx, lmfpd.LoadOptions{})
		if err != nil {
			common.SysError(common.LogText("failed to load Dubias reference data: %v", err))
			return nil, err
		}
		fingerprintDetector.Store(detector)
		return detector, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case loaded := <-result:
		if loaded.Err != nil {
			return nil, loaded.Err
		}
		return loaded.Val.(*lmfpd.Detector), nil
	}
}
