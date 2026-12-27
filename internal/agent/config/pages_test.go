/*
Copyright The Treebind Authors.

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

package config_test

import (
	"testing"

	"github.com/treebind/treebind/internal/agent/config"
	"github.com/treebind/treebind/internal/agent/gittest"
)

// The commands of the pages of docs/ read the variables of the agent's container, and the tests that run them set these names.
func TestTheCommandsOfThePagesReadTheVariablesOfTheAgent(t *testing.T) {
	if gittest.MountPathVariable != config.EnvMountPath || gittest.SubPathVariable != config.EnvSubPath {
		t.Errorf("the pages are run with %s and %s, and the agent has %s and %s",
			gittest.MountPathVariable, gittest.SubPathVariable, config.EnvMountPath, config.EnvSubPath)
	}
}
