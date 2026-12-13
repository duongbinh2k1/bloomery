"""CSV export for the facilities spreadsheet."""

from bookings.model import Booking
from bookings.timeparse import format_time

HEADER = ["room", "start", "end", "minutes", "title"]


def to_csv(bookings: list[Booking]) -> str:
    """One line per booking, with a header line."""
    lines = [",".join(HEADER)]
    for b in bookings:
        row = [b.room, format_time(b.start), format_time(b.end), str(b.minutes), b.title]
        lines.append(",".join(row))
    return "\n".join(lines) + "\n"
