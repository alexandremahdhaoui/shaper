//go:build unit

// Copyright 2026 Alexandre Mahdhaoui
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package v1alpha1

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOnlyTheLabelsThatShaperWritesAreInternal(t *testing.T) {
	machine := uuid.New()
	for key, isInternal := range map[string]bool{
		NewUUIDLabelSelector(machine):                             true,
		Arm32BuildarchLabelSelector:                               true,
		Arm64BuildarchLabelSelector:                               true,
		I386BuildarchLabelSelector:                                true,
		X8664BuildarchLabelSelector:                               true,
		DefaultAssignmentLabel:                                    true,
		"shaper.amahdha.com/owner":                                false,
		"shaper.amahdha.com/default-assignment-owner":             false,
		"backup.example.com/shaper.amahdha.com":                   false,
		"backup.uuid.shaper.amahdha.com/" + machine.String():      false,
		"team.buildarch.shaper.amahdha.com/arm64":                 false,
		"myshaper.amahdha.com/default-assignment":                 false,
		"uuid.shaper.amahdha.com.example.com/" + machine.String(): false,
		"team": false,
	} {
		assert.Equal(t, isInternal, IsInternalLabel(key), key)
	}
}

func TestALabelOfAForeignDomainIsNoContentID(t *testing.T) {
	contentID := uuid.New()
	names, ids, err := UUIDLabelSelectors(map[string]string{
		NewUUIDLabelSelector(contentID):         "ignition",
		"backup.uuid.shaper.amahdha.com/monday": "tape",
	})

	require.NoError(t, err)
	assert.Equal(t, map[uuid.UUID]string{contentID: "ignition"}, names)
	assert.Equal(t, map[string]uuid.UUID{"ignition": contentID}, ids)
}
