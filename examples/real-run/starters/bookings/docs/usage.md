# Using bookings

This guide walks through booking rooms, finding free time and exporting
the day for the facilities spreadsheet.

## Booking a room

Make a `Booking` from a room name, a start and end time (`HH:MM`, 24-hour
clock) and an optional title, then add it to the day's `Schedule`:

```python
from bookings import Booking, Schedule

day = Schedule()
ok = day.add(Booking.parse("Oak", "09:00", "10:00", "Standup"))
```

`add` returns `True` when the booking was made and `False` when the room
is already taken for part of that time, so check its result before you
tell anyone the room is theirs.

A booking knows its length: `Booking.duration` is the number of minutes
it lasts.

## Cancelling

Remove a booking with `day.remove(booking)`. The room is free again at
once.

## Finding free time

`day.free_slots("Oak")` lists the gaps in Oak's day between 08:00 and
18:00, the office's opening hours, as strings such as `"10:00-12:00"`.

## Exporting

`to_csv(day.bookings())` gives the day as CSV, one line per booking.
Pass `header=False` to leave out the header line when you append to an
existing sheet.
