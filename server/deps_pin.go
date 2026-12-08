//go:build depspin

package main

import (
	_ "charm.land/catwalk/v3/pkg/catwalk"
	_ "charm.land/catwalk/v3/pkg/embedded"
	_ "github.com/anthropics/anthropic-sdk-go/v2"
	_ "github.com/openai/openai-go/v4"
)
