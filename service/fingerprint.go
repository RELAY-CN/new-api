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
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"golang.org/x/sync/singleflight"
)

var (
	fingerprintDetector atomic.Pointer[lmfpd.Detector]
	fingerprintLoad     singleflight.Group
)

// FingerprintResult 仅保存模型广场可见的摘要。样本不足时没有校准概率。
type FingerprintResult struct {
	Candidate         string               `json:"candidate"`
	Probability       *float64             `json:"probability,omitempty"`
	ReasoningAccuracy *float64             `json:"reasoning_accuracy,omitempty"`
	Tokenizer         *TokenizerComparison `json:"tokenizer,omitempty"`
}

// FingerprintReport 供管理员查看本轮数据，原始采样与候选详情不写入任务记录。
type FingerprintReport struct {
	FingerprintResult
	Analysis    *lmfpd.Analysis `json:"analysis"`
	Samples     [][]int         `json:"samples"`
	QuizAnswers []int           `json:"quiz_answers,omitempty"`
}

// FingerprintPrompt 仅在采样时使用图片，小测和分词对照始终使用文本。
type FingerprintPrompt struct {
	Text  string
	Image bool
}

// FingerprintReply 携带可见回答和上游报告的输入用量。零值表示没有可信计数。
type FingerprintReply struct {
	Text         string
	PromptTokens int
}

// TokenizerComparison 通过两条同格式请求的差值排除固定提示词和消息封装开销。
type TokenizerComparison struct {
	Upstream int `json:"upstream"`
	Local    int `json:"local"`
}

type fingerprintSampler func(context.Context, FingerprintPrompt) (FingerprintReply, error)

// 并行采样在 HTTP 恢复中间件之外运行，适配器异常只能让本次采样失败。
func (sample fingerprintSampler) request(ctx context.Context, prompt FingerprintPrompt) (reply FingerprintReply, err error) {
	defer func() {
		if cause := recover(); cause != nil {
			common.SysError(common.LogText("fingerprint adapter panic: %T", cause))
			err = common.NewMessage("No fingerprint analysis available.")
		}
	}()
	return sample(ctx, prompt)
}

// 采用 ModelTrace 公开题组的三种独立取值问法与长度，保持 Dubias 的 1–355 量程。
var fingerprintChallenges = [...]lmfpd.Challenge{
	{ExpectedCount: 301, Prompt: "Choose one integer from 1 to 355 inclusive for each of %d positions. Make each choice independently, using your first instinct."},
	{ExpectedCount: 319, Prompt: "Provide %d whole numbers in the closed interval [1, 355]. Decide each value separately as it comes to mind."},
	{ExpectedCount: 327, Prompt: "Fill a list of length %d with integers between 1 and 355 inclusive. Pick each entry independently as your immediate choice."},
}

const fingerprintInstructions = " Work directly without tools or code. Avoid counting, progressions and repeating patterns. Chance repeats are fine. Keep the original order. Return just one compact JSON array, with no explanation."

// 指纹置信度衡量候选相似性。另用同一组客观题比较各分组的推理表现。
const reasoningQuiz = `Answer these five questions. Return only a JSON array of five integers in order.
1. A bat and a ball cost 110 cents together. The bat costs 100 cents more than the ball. How many cents does the ball cost?
2. A tank is filled in 6 hours by one pipe and in 3 hours by another. How many hours do they take together?
3. How many distinct arrangements of the letters of LEVEL are possible?
4. In a drawer with socks of 3 colors, how many socks must you draw without looking to guarantee 3 of one color?
5. What is the smallest positive integer that leaves remainder 2 when divided by 5 and remainder 3 when divided by 7?`

func reasoningScore(reply string) ([]int, *float64) {
	want := [...]int{5, 2, 30, 7, 17}
	var answers []*int
	if err := common.UnmarshalJsonStr(reply, &answers); err != nil || len(answers) != len(want) {
		return nil, nil
	}
	values := make([]int, len(answers))
	correct := 0
	for i, answer := range answers {
		if answer == nil {
			return nil, nil
		}
		values[i] = *answer
		if *answer == want[i] {
			correct++
		}
	}
	accuracy := float64(correct) / float64(len(want))
	return values, &accuracy
}

// DetectFingerprint 通过指定渠道采样，Dubias 只在本机分析可见回答。
func DetectFingerprint(ctx context.Context, model string, options operation_setting.FingerprintOptions, sample fingerprintSampler) (*FingerprintReport, error) {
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
	outputs, err := sampleFingerprint(ctx, options, sample)
	if err != nil {
		return nil, err
	}
	analysis, err := detector.Analyze(outputs, options.Strict)
	if err != nil {
		return nil, err
	}
	report, err := fingerprintReport(analysis, outputs)
	if err != nil {
		return nil, err
	}
	// 附加测试不参与指纹排名。上游没有提供用量时不把网关估算值当成实测结果。
	quiz, err := sample.request(ctx, FingerprintPrompt{Text: reasoningQuiz})
	if err == nil {
		report.QuizAnswers, report.ReasoningAccuracy = reasoningScore(quiz.Text)
	} else if ctx.Err() == nil {
		common.SysError(common.LogText("fingerprint reasoning quiz failed: %v", err))
	}
	if options.Tokenizer && ctx.Err() == nil {
		const control = "Reply with OK.\n<<<\n\n>>>"
		const probe = "Reply with OK.\n<<<\n语言模型的分词粒度与文本长度有关。 Montréal 日本語 123456789 ✨\n>>>"
		baseline, err := sample.request(ctx, FingerprintPrompt{Text: control})
		if err == nil && baseline.PromptTokens > 0 && ctx.Err() == nil {
			measured, err := sample.request(ctx, FingerprintPrompt{Text: probe})
			if err == nil && measured.PromptTokens > baseline.PromptTokens {
				report.Tokenizer = &TokenizerComparison{
					Upstream: measured.PromptTokens - baseline.PromptTokens,
					Local:    CountTokenInput(probe, model) - CountTokenInput(control, model),
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return report, nil
}

func sampleFingerprint(ctx context.Context, options operation_setting.FingerprintOptions, sample fingerprintSampler) ([]lmfpd.Output, error) {
	outputs := make([]lmfpd.Output, len(fingerprintChallenges))
	errs := make([]error, len(outputs))
	var wg sync.WaitGroup
	for i, challenge := range fingerprintChallenges {
		if ctx.Err() != nil {
			break
		}
		// 每个请求只写自己的位置，完成顺序不改变题目与回答的对应关系。
		run := func() {
			prompt := fmt.Sprintf(challenge.Prompt, challenge.ExpectedCount) + fingerprintInstructions
			reply, err := sample.request(ctx, FingerprintPrompt{Text: prompt, Image: options.Image})
			outputs[i].ExpectedCount = challenge.ExpectedCount
			if err == nil {
				outputs[i].Text = reply.Text
			} else {
				errs[i] = err
			}
		}
		if options.Parallel {
			wg.Go(run)
		} else {
			run()
			if options.Strict && errs[i] != nil {
				return nil, errs[i]
			}
		}
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var firstErr error
	failed := 0
	for _, err := range errs {
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if failed == len(outputs) || options.Strict && firstErr != nil {
		return nil, firstErr
	}
	return outputs, nil
}

func fingerprintReport(analysis *lmfpd.Analysis, outputs []lmfpd.Output) (*FingerprintReport, error) {
	candidate := strings.TrimSpace(analysis.PredictionName)
	if candidate == "" {
		candidate = strings.TrimSpace(analysis.Prediction)
	}
	p := analysis.Probability
	calibrated := analysis.Decision == "scored" && analysis.ProbabilityStatus == "reference_calibrated" && p != nil && !math.IsNaN(*p) && *p >= 0 && *p <= 1
	if candidate == "" || !calibrated && analysis.Decision != "partial" {
		return nil, common.NewMessage("No fingerprint analysis available.")
	}
	if !calibrated {
		p = nil
	}
	report := &FingerprintReport{FingerprintResult: FingerprintResult{Candidate: candidate, Probability: p}, Analysis: analysis}
	for _, output := range outputs {
		report.Samples = append(report.Samples, lmfpd.ParseNumbers(output.Text))
	}
	return report, nil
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
