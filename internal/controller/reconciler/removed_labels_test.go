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

package reconciler

import (
	"context"
	"testing"

	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/go-logr/logr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTheAssignmentReconcilerRemovesTheLabelsThatTheSpecNoLongerAsksFor(t *testing.T) {
	removedMachine, keptMachine := uuid.New(), uuid.New()

	tests := []struct {
		name     string
		labels   map[string]string
		spec     v1alpha1.AssignmentSpec
		expected map[string]string
	}{
		{
			name: "a removed machine, a removed buildarch and a removed default",
			labels: map[string]string{
				"team":                                  "storage",
				"shaper.amahdha.com/owner":              "alice",
				"backup.example.com/shaper.amahdha.com": "daily",
				v1alpha1.DefaultAssignmentLabel:         "",
				v1alpha1.NewUUIDLabelSelector(removedMachine): "",
				v1alpha1.NewUUIDLabelSelector(keptMachine):    "",
				v1alpha1.Arm64BuildarchLabelSelector:          "",
				v1alpha1.X8664BuildarchLabelSelector:          "",
			},
			spec: v1alpha1.AssignmentSpec{SubjectSelectors: v1alpha1.SubjectSelectors{
				BuildarchList: []v1alpha1.Buildarch{v1alpha1.X8664},
				UUIDList:      []string{keptMachine.String()},
			}},
			expected: map[string]string{
				"team":                                  "storage",
				"shaper.amahdha.com/owner":              "alice",
				"backup.example.com/shaper.amahdha.com": "daily",
				v1alpha1.NewUUIDLabelSelector(keptMachine): "",
				v1alpha1.X8664BuildarchLabelSelector:       "",
			},
		},
		{
			name: "an empty buildarch list keeps the labels that the webhook wrote for every buildarch",
			labels: map[string]string{
				v1alpha1.NewUUIDLabelSelector(removedMachine): "",
				v1alpha1.Arm32BuildarchLabelSelector:          "",
				v1alpha1.Arm64BuildarchLabelSelector:          "",
				v1alpha1.I386BuildarchLabelSelector:           "",
				v1alpha1.X8664BuildarchLabelSelector:          "",
			},
			expected: map[string]string{
				v1alpha1.Arm32BuildarchLabelSelector: "",
				v1alpha1.Arm64BuildarchLabelSelector: "",
				v1alpha1.I386BuildarchLabelSelector:  "",
				v1alpha1.X8664BuildarchLabelSelector: "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			assignment := &v1alpha1.Assignment{
				ObjectMeta: metav1.ObjectMeta{Name: "assignment", Namespace: "default", Labels: tt.labels},
				Spec:       tt.spec,
			}
			kubernetes := fake.NewClientBuilder().WithScheme(scheme).WithObjects(assignment).Build()
			key := client.ObjectKeyFromObject(assignment)

			_, err := (&AssignmentReconciler{Client: kubernetes, Scheme: scheme, Log: logr.Discard()}).
				Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			var stored v1alpha1.Assignment
			require.NoError(t, kubernetes.Get(context.Background(), key, &stored))
			assert.Equal(t, tt.expected, stored.Labels)
		})
	}
}
