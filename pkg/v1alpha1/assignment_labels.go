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
	"errors"
	"fmt"

	"github.com/google/uuid"
)

func (a *Assignment) ForeignLabelsAndLabelsOfTheSpec() (map[string]string, error) {
	labels := make(map[string]string, len(a.Labels))
	for key, value := range a.Labels {
		if !IsInternalLabel(key) {
			labels[key] = value
		}
	}

	buildarchList := a.Spec.SubjectSelectors.BuildarchList
	if len(buildarchList) == 0 {
		buildarchList = AllowedBuildarchList
	}
	for _, buildarch := range buildarchList {
		labels[LabelSelector(buildarch.String(), BuildarchPrefix)] = ""
	}

	if a.Spec.IsDefault {
		labels[DefaultAssignmentLabel] = ""
	}

	var invalidMachines error
	for _, machine := range a.Spec.SubjectSelectors.UUIDList {
		id, err := uuid.Parse(machine)
		if err != nil {
			invalidMachines = errors.Join(invalidMachines, fmt.Errorf("parsing machine UUID %q: %w", machine, err))
			continue
		}
		labels[NewUUIDLabelSelector(id)] = ""
	}

	return labels, invalidMachines
}
