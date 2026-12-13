//go:build rocm && linux && amd64

package resident

import _ "embed"

//go:embed kernels.cu
var HIPSource string
