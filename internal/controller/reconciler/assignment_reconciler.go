// Copyright 2024 Alexandre Mahdhaoui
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
	"errors"
	"maps"

	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/go-logr/logr"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type AssignmentReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	Log    logr.Logger
}

var _ reconcile.Reconciler = &AssignmentReconciler{}

func (r *AssignmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithValues("assignment", req.NamespacedName)

	var assignment v1alpha1.Assignment
	if err := r.Get(ctx, req.NamespacedName, &assignment); err != nil {
		if apierrors.IsNotFound(err) {
			log.V(1).Info("Assignment not found, likely deleted")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, errors.Join(err, errors.New("failed to get assignment"))
	}

	labels := userLabelsAndLabelsOfTheSpec(&assignment, log)
	if maps.Equal(labels, assignment.Labels) {
		log.V(1).Info("No label update needed")
		return ctrl.Result{}, nil
	}

	log.Info("Updating Assignment labels", "before", assignment.Labels, "after", labels)
	assignment.Labels = labels
	if err := r.Update(ctx, &assignment); err != nil {
		log.Error(err, "Failed to update Assignment labels")
		return ctrl.Result{}, errors.Join(err, errors.New("failed to update assignment labels"))
	}

	return ctrl.Result{}, nil
}

func userLabelsAndLabelsOfTheSpec(assignment *v1alpha1.Assignment, log logr.Logger) map[string]string {
	labels := make(map[string]string, len(assignment.Labels))
	for key, value := range assignment.Labels {
		if !v1alpha1.IsInternalLabel(key) {
			labels[key] = value
		}
	}

	buildarchList := assignment.Spec.SubjectSelectors.BuildarchList
	if len(buildarchList) == 0 {
		buildarchList = assignment.GetBuildarchList()
	}
	for _, buildarch := range buildarchList {
		labels[v1alpha1.LabelSelector(buildarch.String(), v1alpha1.BuildarchPrefix)] = ""
	}

	for _, machine := range assignment.Spec.SubjectSelectors.UUIDList {
		id, err := uuid.Parse(machine)
		if err != nil {
			log.Error(err, "Invalid UUID in subjectSelectors", "uuid", machine)
			continue
		}
		labels[v1alpha1.NewUUIDLabelSelector(id)] = ""
	}

	if assignment.Spec.IsDefault {
		labels[v1alpha1.DefaultAssignmentLabel] = ""
	}

	return labels
}
