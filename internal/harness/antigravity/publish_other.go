//go:build !darwin && !linux

package antigravity

import "errors"

func publishPlugin(string, string, bool) error {
	return errors.New("Antigravity requires macOS or Linux")
}
