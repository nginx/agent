// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package helpers

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMatchingLogLines(t *testing.T) {
	logs := "level=INFO msg=\"started\"\n" +
		"level=ERROR msg=\"failed to apply\"\n" +
		"level=DEBUG msg=\"ok\"\n" +
		"level=ERROR msg=\"second error\"\n"

	assert.Equal(t, []string{
		`level=ERROR msg="failed to apply"`,
		`level=ERROR msg="second error"`,
	}, matchingLogLines(logs, "level=ERROR"))
	assert.Empty(t, matchingLogLines(logs, "manifest file is empty"))
}
