package components

import (
	"fmt"
	"strings"

	"github.com/christiannarbon/ois/internal/spec"
)

// CheckSupported returns an error listing profile features this build cannot deploy yet:
// `external:` services and `secrets: existing`. Render is unaffected — users can still
// inspect a production render. Remove a check when its feature can be deployed.
func CheckSupported(rc RenderContext) error {
	p := rc.Profile
	var missing []string
	for _, name := range []string{"storage", "kafka", "catalog"} {
		if p.IsExternal(name) {
			missing = append(missing, "external "+name)
		}
	}
	if p.Secrets == spec.SecretsExisting {
		missing = append(missing, "secrets: existing")
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("profile %q uses features this version of ois cannot deploy yet:\n  - %s\nrun \"ois render --profile %s\" to inspect what would be applied",
		p.Name, strings.Join(missing, "\n  - "), p.Name)
}
