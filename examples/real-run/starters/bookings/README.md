# bookings

Meeting-room bookings for a small office: rooms are booked in whole
minutes within a day, a room cannot be double-booked, and the day's
bookings export to CSV for the facilities spreadsheet.

```python
from bookings import Booking, Schedule, to_csv

s = Schedule()
s.add(Booking.parse("Oak", "09:00", "10:00", "Standup"))
s.free_slots("Oak", "08:00", "12:00")   # [(480, 540), (600, 720)]
print(to_csv(s.bookings()))
```

## Layout

- `bookings/timeparse.py`: `HH:MM` strings to minutes after midnight and back.
- `bookings/model.py`: `Booking`, validated on creation.
- `bookings/schedule.py`: `Schedule` keeps bookings per room and refuses
  conflicts (`Conflict`); `free_slots` lists the gaps.
- `bookings/export.py`: CSV export.

## Tests

```bash
python3 -m unittest discover -s tests -t . -v
```

Standard library only; Python 3.10 or later.
