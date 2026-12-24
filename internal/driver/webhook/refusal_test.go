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
	"github.com/alexandremahdhaoui/shaper/internal/types"
	"github.com/alexandremahdhaoui/shaper/internal/util/mocks/mockadapter"
	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestTheRefusalOfAnAssignmentNamesTheOtherAssignment(t *testing.T) {
	const machine = "47c6da67-7477-4970-aa03-84e48ff4f6ad"
	other := types.Assignment{Name: "older", Namespace: "machines"}

	for kind, test := range map[string]struct {
		spec     v1alpha1.AssignmentSpec
		expected string
	}{
		"a second default for one buildarch": {
			spec: v1alpha1.AssignmentSpec{IsDefault: true, SubjectSelectors: v1alpha1.SubjectSelectors{
				BuildarchList: []v1alpha1.Buildarch{v1alpha1.Arm64},
			}},
			expected: `assignment machines/older is already the default for buildarch "arm64"`,
		},
		"a second assignment for one machine": {
			spec: v1alpha1.AssignmentSpec{SubjectSelectors: v1alpha1.SubjectSelectors{
				UUIDList: []string{machine},
			}},
			expected: `machine "` + machine + `" already belongs to assignment machines/older`,
		},
	} {
		for _, metadata := range []metav1.ObjectMeta{
			{Namespace: "machines", Name: "newer"},
			{Namespace: "laboratory", Name: "older"},
			{Namespace: "laboratory", Name: "newer"},
		} {
			t.Run(kind+" from "+metadata.Namespace+"/"+metadata.Name, func(t *testing.T) {
				require.ErrorContains(t, answerOfTheWebhook(t, other, metadata, test.spec), test.expected)
			})
		}
		t.Run(kind+" is no update of the same assignment", func(t *testing.T) {
			require.NoError(t, answerOfTheWebhook(t, other, metav1.ObjectMeta{Namespace: "machines", Name: "older"}, test.spec))
		})
	}
}

func answerOfTheWebhook(t *testing.T, stored types.Assignment, metadata metav1.ObjectMeta, spec v1alpha1.AssignmentSpec) error {
	t.Helper()
	assignments, profiles := mockadapter.NewMockAssignment(t), mockadapter.NewMockProfile(t)
	profiles.EXPECT().GetInNamespace(mock.Anything, mock.Anything, mock.Anything).Return(types.Profile{}, nil)
	assignments.EXPECT().FindDefaultByBuildarch(mock.Anything, "arm64").Return(stored, nil).Maybe()
	assignments.EXPECT().FindBySelectors(mock.Anything, mock.Anything).Return(stored, nil).Maybe()
	assignment := &v1alpha1.Assignment{ObjectMeta: metadata, Spec: spec}
	w := webhook.NewAssignment(assignments, profiles)
	require.NoError(t, w.Default(context.Background(), assignment))

	_, err := w.ValidateCreate(context.Background(), assignment)
	return err
}
