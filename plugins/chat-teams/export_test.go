package teams

import "time"

// SetNow replaces the provider's clock.
func SetNow(p *Provider, now func() time.Time) { p.now = now }
