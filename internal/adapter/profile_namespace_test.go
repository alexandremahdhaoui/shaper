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
	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTheProfileAdapterServesContentOnlyFromTheNamespaceOfItsConfig(t *testing.T) {
	contentID := uuid.New()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	stored := &v1alpha1.ProfileList{}
	for _, namespace := range []string{"another", "machines"} {
		stored.Items = append(stored.Items, v1alpha1.Profile{ObjectMeta: metav1.ObjectMeta{
			Name:      "copied",
			Namespace: namespace,
			Labels:    map[string]string{v1alpha1.NewUUIDLabelSelector(contentID): "ignition"},
		}})
	}
	kubernetes := fake.NewClientBuilder().WithScheme(scheme).WithLists(stored).Build()

	for configured, expected := range map[string][]string{
		"machines": {"machines"},
		"another":  {"another"},
		"":         {"another", "machines"},
	} {
		t.Run("namespace "+configured, func(t *testing.T) {
			profiles, err := adapter.NewProfile(kubernetes, configured).ListByContentID(context.Background(), contentID)
			require.NoError(t, err)

			var found []string
			for _, profile := range profiles {
				found = append(found, profile.Namespace)
			}
			assert.Equal(t, expected, found)
		})
	}

	t.Run("content of another namespace is not found", func(t *testing.T) {
		_, err := adapter.NewProfile(kubernetes, "empty").ListByContentID(context.Background(), contentID)
		assert.ErrorIs(t, err, adapter.ErrProfileNotFound)
	})
}
