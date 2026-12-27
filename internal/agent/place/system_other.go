//go:build !linux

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

package place

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// The agent runs on Linux. This is what the package needs to be built and tested on the machine of a developer.

func changedAt(fs.FileInfo) int64 { return 0 }

func renameNew(*os.File, string, string) error { return errors.ErrUnsupported }

func readAlready(*os.File, string) {}

func syncVolume(*os.File) error { return syscall.Sync() }
