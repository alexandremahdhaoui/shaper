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

package adapter_test

import (
	"context"
	"testing"

	"github.com/alexandremahdhaoui/shaper/internal/adapter"
	"github.com/alexandremahdhaoui/shaper/internal/types"
	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTheAssignmentAdapterSearchesOnlyTheNamespaceOfItsConfig(t *testing.T) {
	machine := uuid.New()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	stored := &v1alpha1.AssignmentList{}
	for _, namespace := range []string{"another", "machines"} {
		stored.Items = append(stored.Items,
			v1alpha1.Assignment{
				ObjectMeta: metav1.ObjectMeta{Name: "default-of-x86", Namespace: namespace, Labels: map[string]string{
					v1alpha1.DefaultAssignmentLabel:      "",
					v1alpha1.X8664BuildarchLabelSelector: "",
				}},
			},
			v1alpha1.Assignment{
				ObjectMeta: metav1.ObjectMeta{Name: "one-machine", Namespace: namespace, Labels: map[string]string{
					v1alpha1.NewUUIDLabelSelector(machine): "",
					v1alpha1.X8664BuildarchLabelSelector:   "",
				}},
			},
		)
	}
	kubernetes := fake.NewClientBuilder().WithScheme(scheme).WithLists(stored).Build()
	selectors := types.IPXESelectors{UUID: machine, Buildarch: v1alpha1.X8664.String()}

	for configured, expected := range map[string]string{"machines": "machines", "another": "another", "": "another"} {
		t.Run("namespace "+configured, func(t *testing.T) {
			assignments := adapter.NewAssignment(kubernetes, configured)

			found, err := assignments.FindDefaultByBuildarch(context.Background(), v1alpha1.X8664.String())
			require.NoError(t, err)
			assert.Equal(t, "default-of-x86", found.Name)
			assert.Equal(t, expected, found.Namespace)

			found, err = assignments.FindBySelectors(context.Background(), selectors)
			require.NoError(t, err)
			assert.Equal(t, "one-machine", found.Name)
			assert.Equal(t, expected, found.Namespace)
		})
	}

	t.Run("a request without a machine never gets the assignment of a machine", func(t *testing.T) {
		withoutMachine := types.IPXESelectors{Buildarch: v1alpha1.X8664.String()}
		_, err := adapter.NewAssignment(kubernetes, "machines").FindBySelectors(context.Background(), withoutMachine)
		assert.ErrorIs(t, err, adapter.ErrAssignmentNotFound)
	})

	t.Run("an assignment of another namespace is not found", func(t *testing.T) {
		_, err := adapter.NewAssignment(kubernetes, "empty").FindBySelectors(context.Background(), selectors)
		assert.ErrorIs(t, err, adapter.ErrAssignmentNotFound)
	})
}
