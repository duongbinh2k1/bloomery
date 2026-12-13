package ledger

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"example.com/money"
)

func sample(t *testing.T) *Ledger {
	t.Helper()
	f, err := os.Open("testdata/sample.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	entries, err := ParseCSV(f)
	if err != nil {
		t.Fatal(err)
	}
	return New(entries...)
}

func TestBalance(t *testing.T) {
	l := sample(t)
	for account, want := range map[string]money.Amount{"ana": 4250, "ben": -50, "chi": -4200, "nobody": 0} {
		if got := l.Balance(account); got != want {
			t.Errorf("Balance(%q) = %v, want %v", account, got, want)
		}
	}
}

func TestAccounts(t *testing.T) {
	if got, want := sample(t).Accounts(), []string{"ana", "ben", "chi"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Accounts() = %v, want %v", got, want)
	}
}

func TestParseCSVErrors(t *testing.T) {
	for name, in := range map[string]string{
		"header":   "when,who,what,how much\n",
		"amount":   "date,account,memo,amount\n2026-01-02,ana,lunch,12.345\n",
		"columns":  "date,account,memo,amount\n2026-01-02,ana,12.00\n",
		"no input": "",
	} {
		if _, err := ParseCSV(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestBalancesTable(t *testing.T) {
	want := "" +
		"Account  Balance\n" +
		"-------  -------\n" +
		"ana        42.50\n" +
		"ben        -0.50\n" +
		"chi       -42.00\n"
	if got := Balances(sample(t)); got != want {
		t.Errorf("Balances() =\n%s\nwant\n%s", got, want)
	}
}
