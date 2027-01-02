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
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectFingerprintHonorsCancellationBeforeSampling(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := DetectFingerprint(ctx, "model", operation_setting.DefaultFingerprintOptions(), func(context.Context, FingerprintPrompt) (FingerprintReply, error) {
		t.Fatal("cancelled check attempted to sample the channel")
		return FingerprintReply{}, nil
	})

	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, result)
}

func TestFingerprintRoundUsesConcurrentSamplesAndKeepsChallengeOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var started atomic.Int32
	ready := make(chan struct{})
	options := operation_setting.DefaultFingerprintOptions()
	assert.True(t, options.Stream)
	assert.False(t, options.WebSocket || options.Tokenizer || options.Image || options.Strict)
	samples, err := sampleFingerprint(ctx, options, func(ctx context.Context, prompt FingerprintPrompt) (FingerprintReply, error) {
		if started.Add(1) == 3 {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return FingerprintReply{}, ctx.Err()
		}
		assert.False(t, prompt.Image)
		assert.Contains(t, prompt.Text, "355")
		return FingerprintReply{Text: prompt.Text}, nil
	})
	require.NoError(t, err)
	require.Len(t, samples, 3)
	for i, n := range []int{301, 319, 327} {
		assert.Equal(t, n, samples[i].ExpectedCount)
		assert.Contains(t, samples[i].Text, fmt.Sprint(n))
	}
}

func TestFingerprintRoundRelaxedAndStrictSampling(t *testing.T) {
	options := operation_setting.FingerprintOptions{Image: true}
	failed := errors.New("missing sample")
	for _, strict := range []bool{false, true} {
		options.Strict = strict
		calls := 0
		samples, err := sampleFingerprint(t.Context(), options, func(ctx context.Context, prompt FingerprintPrompt) (FingerprintReply, error) {
			calls++
			assert.True(t, prompt.Image)
			if calls == 1 {
				return FingerprintReply{}, failed
			}
			return FingerprintReply{Text: "42 93 82"}, nil
		})
		if strict {
			require.ErrorIs(t, err, failed)
			assert.Equal(t, 1, calls)
		} else {
			require.NoError(t, err)
			assert.Equal(t, 3, calls)
			assert.Empty(t, samples[0].Text)
			assert.Equal(t, "42 93 82", samples[1].Text)
		}
	}
}

func TestFingerprintSamplerFailureDoesNotExposeAdapterInternals(t *testing.T) {
	_, err := sampleFingerprint(t.Context(), operation_setting.DefaultFingerprintOptions(), func(context.Context, FingerprintPrompt) (FingerprintReply, error) {
		panic("private adapter detail")
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "private adapter detail")
}

func TestFingerprintReportDistinguishesPartialRankingFromCalibratedProbability(t *testing.T) {
	a := &lmfpd.Analysis{Decision: "partial", PredictionName: "candidate", UsedOutputs: 2, Probability: new(0.8)}
	result, err := fingerprintReport(a, nil)
	require.NoError(t, err)
	assert.Nil(t, result.Probability)
	a.Decision = "unscorable"
	_, err = fingerprintReport(a, nil)
	require.Error(t, err)
}

func TestFingerprintReasoningAccuracySeparatesZeroFromMissingAnswers(t *testing.T) {
	for reply, expected := range map[string]float64{
		`[5,2,30,7,17]`:    1,
		`[5, 2, 30, 1, 1]`: 0.6,
		`[0,0,0,0,0]`:      0,
	} {
		_, accuracy := reasoningScore(reply)
		require.NotNil(t, accuracy)
		assert.Equal(t, expected, *accuracy)
	}
	for _, reply := range []string{"", "not JSON", `[5,2]`, `[5,2,30,7,17,9]`, `[5,2,30,7,"17"]`, `[5,2,30,7,null]`} {
		_, accuracy := reasoningScore(reply)
		assert.Nil(t, accuracy, reply)
	}
}
