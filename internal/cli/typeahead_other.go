//go:build !linux && !darwin && !windows

package cli

import "os"

func discardTypeahead(*os.File) {}
