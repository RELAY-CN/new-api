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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectFingerprintHonorsCancellationBeforeSampling(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := DetectFingerprint(ctx, func(context.Context, string) (string, error) {
		t.Fatal("cancelled check attempted to sample the channel")
		return "", nil
	})

	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, result)
}

func TestFingerprintReasoningAccuracySeparatesZeroFromMissingAnswers(t *testing.T) {
	for reply, expected := range map[string]float64{
		`[5,2,30,7,17]`:    1,
		`[5, 2, 30, 1, 1]`: 0.6,
		`[0,0,0,0,0]`:      0,
	} {
		accuracy := reasoningAccuracy(reply)
		require.NotNil(t, accuracy)
		assert.Equal(t, expected, *accuracy)
	}
	for _, reply := range []string{"", "not JSON", `[5,2]`, `[5,2,30,7,17,9]`, `[5,2,30,7,"17"]`, `[5,2,30,7,null]`} {
		assert.Nil(t, reasoningAccuracy(reply), reply)
	}
}
