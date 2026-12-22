//go:build !darwin

package antigravity

import "errors"

func publishPlugin(string, string, bool) error { return errors.New("Antigravity requires macOS") }
