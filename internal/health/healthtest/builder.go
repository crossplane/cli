/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package healthtest provides builders for health values in tests.
package healthtest

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/crossplane/cli/v2/internal/health"
)

// HealthBuilder helps construct a *health.Health for tests.
type HealthBuilder struct {
	health *health.Health
}

// NewHealth creates a new HealthBuilder in the given state, with no conditions.
func NewHealth(state health.State) *HealthBuilder {
	return &HealthBuilder{health: &health.Health{State: state}}
}

// WithSynced sets the Synced condition.
func (b *HealthBuilder) WithSynced(status corev1.ConditionStatus, reason, message string) *HealthBuilder {
	b.health.Synced = &health.Condition{Status: status, Reason: reason, Message: message}
	return b
}

// WithReady sets the Ready condition.
func (b *HealthBuilder) WithReady(status corev1.ConditionStatus, reason, message string) *HealthBuilder {
	b.health.Ready = &health.Condition{Status: status, Reason: reason, Message: message}
	return b
}

// Build returns the built health.
func (b *HealthBuilder) Build() *health.Health {
	return b.health
}
