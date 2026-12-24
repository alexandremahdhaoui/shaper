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

package webhook_test

import (
	"context"
	"testing"

	"github.com/alexandremahdhaoui/shaper/internal/driver/webhook"
	"github.com/alexandremahdhaoui/shaper/internal/util/mocks/mockadapter"
	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestTheAssignmentWebhookMakesTheInternalLabelsEqualToTheSpecAndKeepsTheLabelsOfTheUser(t *testing.T) {
	removedMachine, keptMachine := uuid.New(), uuid.New()

	tests := []struct {
		name     string
		labels   map[string]string
		spec     v1alpha1.AssignmentSpec
		expected map[string]string
	}{
		{
			name: "the label of a removed UUID goes away and the label of the user stays",
			labels: map[string]string{
				"team":                                        "storage",
				"shaper.amahdha.com/owner":                    "alice",
				"backup.example.com/shaper.amahdha.com":       "daily",
				v1alpha1.NewUUIDLabelSelector(removedMachine): "",
				v1alpha1.NewUUIDLabelSelector(keptMachine):    "",
				v1alpha1.Arm64BuildarchLabelSelector:          "",
			},
			spec: v1alpha1.AssignmentSpec{SubjectSelectors: v1alpha1.SubjectSelectors{
				BuildarchList: []v1alpha1.Buildarch{v1alpha1.X8664},
				UUIDList:      []string{keptMachine.String()},
			}},
			expected: map[string]string{
				"team":                                     "storage",
				"shaper.amahdha.com/owner":                 "alice",
				"backup.example.com/shaper.amahdha.com":    "daily",
				v1alpha1.NewUUIDLabelSelector(keptMachine): "",
				v1alpha1.X8664BuildarchLabelSelector:       "",
			},
		},
		{
			name:   "a default assignment keeps the label that finds it",
			labels: map[string]string{v1alpha1.DefaultAssignmentLabel: ""},
			spec: v1alpha1.AssignmentSpec{IsDefault: true, SubjectSelectors: v1alpha1.SubjectSelectors{
				BuildarchList: []v1alpha1.Buildarch{v1alpha1.X8664},
			}},
			expected: map[string]string{
				v1alpha1.DefaultAssignmentLabel:      "",
				v1alpha1.X8664BuildarchLabelSelector: "",
			},
		},
		{
			name:   "an assignment that stops being the default loses the label that finds it",
			labels: map[string]string{v1alpha1.DefaultAssignmentLabel: ""},
			spec: v1alpha1.AssignmentSpec{SubjectSelectors: v1alpha1.SubjectSelectors{
				BuildarchList: []v1alpha1.Buildarch{v1alpha1.X8664},
			}},
			expected: map[string]string{v1alpha1.X8664BuildarchLabelSelector: ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assignment := &v1alpha1.Assignment{ObjectMeta: metav1.ObjectMeta{Labels: tt.labels}, Spec: tt.spec}
			w := webhook.NewAssignment(mockadapter.NewMockAssignment(t), mockadapter.NewMockProfile(t))

			require.NoError(t, w.Default(context.Background(), assignment))

			assert.Equal(t, tt.expected, assignment.Labels)
		})
	}
}

func TestTheProfileWebhookKeepsTheLabelsOfTheUserAndRemovesTheUUIDOfHiddenContent(t *testing.T) {
	exposedLabel := v1alpha1.NewUUIDLabelSelector(uuid.New())
	profile := &v1alpha1.Profile{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
			"team":                     "storage",
			"shaper.amahdha.com/owner": "alice",
			exposedLabel:               "exposed",
			v1alpha1.NewUUIDLabelSelector(uuid.New()): "hidden",
		}},
		Spec: v1alpha1.ProfileSpec{AdditionalContent: []v1alpha1.AdditionalContent{
			{Name: "exposed", Exposed: true, Inline: strPtr("a")},
			{Name: "hidden", Inline: strPtr("b")},
		}},
	}

	require.NoError(t, webhook.NewProfile().Default(context.Background(), profile))

	assert.Equal(t, map[string]string{
		"team":                     "storage",
		"shaper.amahdha.com/owner": "alice",
		exposedLabel:               "exposed",
	}, profile.Labels)
}
