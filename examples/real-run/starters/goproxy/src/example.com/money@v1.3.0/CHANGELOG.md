# Changelog

## v1.3.0

- Fix: `String` dropped the sign of amounts between -1.00 and 0
  (-0.50 printed as "0.50").
- `Allocate` splits an amount into equal parts without losing cents.

## v1.2.0

- `Sum` adds any number of amounts.

## v1.1.0

- `Parse` accepts amounts without a whole part (".50").
