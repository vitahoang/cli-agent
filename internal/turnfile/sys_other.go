//go:build !unix

package turnfile

import "os"

// Background turns exist on unix only; the package still builds elsewhere.
const noFollow = 0

func flock(*os.File) error { return nil }
