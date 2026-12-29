// Package icons supplies the same launcher and small-size artwork to the
// desktop host and installers. The small mark simplifies the ears.
package icons

import _ "embed"

//go:embed app-256.png
var App []byte

//go:embed app-32.png
var Tray []byte

//go:embed template.png
var Template []byte
