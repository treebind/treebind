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

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/treebind/treebind/internal/bridge/check"
	"github.com/treebind/treebind/internal/bridge/driver"
	"github.com/treebind/treebind/internal/bridge/settings"
)

// errBroken says that a driver does not keep a rule.
var errBroken = errors.New("a rule is broken")

// tryDriver tries the driver of the settings, and says what came of each rule. With the files of two versions of an
// object it also writes to the application.
func tryDriver(ctx context.Context, s settings.Settings, paths []string, stdout, stderr io.Writer) error {
	if len(paths) > 0 && s.Options.OneWay {
		return configError{errors.New("this application is only read, and nothing is written to it: leave out the files")}
	}
	files := make([][]byte, 0, len(paths))
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			return configError{err}
		}
		files = append(files, content)
	}
	app, err := driver.New(s.Driver, func(line string) { _, _ = fmt.Fprintln(stderr, line) })
	if err != nil {
		return configError{err}
	}
	tried, broken := 0, 0
	err = check.Driver(ctx, app, s.Object, files, func(r check.Result) {
		tried++
		switch {
		case r.Err != nil:
			broken++
			_, _ = fmt.Fprintf(stdout, "FAILED  %s: %v\n", r.Rule, r.Err)
		case r.Note != "":
			_, _ = fmt.Fprintf(stdout, "ok      %s (%s)\n", r.Rule, r.Note)
		default:
			_, _ = fmt.Fprintf(stdout, "ok      %s\n", r.Rule)
		}
	})
	if errors.As(err, new(check.FilesError)) {
		return configError{err}
	}
	if err != nil {
		return err
	}
	if broken > 0 {
		_, _ = fmt.Fprintf(stdout, "Rules tried: %d, broken: %d. One that needs a broken one was not tried.\n", tried, broken)
		return errBroken
	}
	_, _ = fmt.Fprintf(stdout, "The driver keeps the %d rules that were tried.\n", tried)
	return nil
}
