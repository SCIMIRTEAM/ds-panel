// Package theme shares the declarative theme contract with the browser.
package theme

import _ "embed"

//go:embed contract.json
var Contract []byte
