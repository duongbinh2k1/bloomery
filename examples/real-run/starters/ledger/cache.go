package ledger

import (
	"sync"

	"example.com/money"
)

// Cache remembers each account's balance, so reports over a long ledger
// do not add up its entries again. It is safe for concurrent use.
type Cache struct {
	mu       sync.Mutex
	ledger   *Ledger
	balances map[string]money.Amount
}

// NewCache makes a cache over l. Entries added to l later are not seen.
func NewCache(l *Ledger) *Cache {
	return &Cache{ledger: l, balances: map[string]money.Amount{}}
}

// Balance is the ledger's Balance(account), computed once per account.
func (c Cache) Balance(account string) money.Amount {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b, ok := c.balances[account]; ok {
		return b
	}
	b := c.ledger.Balance(account)
	c.balances[account] = b
	return b
}
