"""All bookings of a day, with conflicts refused."""

from bookings.model import Booking
from bookings.timeparse import parse_time


class Conflict(Exception):
    """The room is already booked for part of the requested time."""

    def __init__(self, wanted: Booking, existing: Booking) -> None:
        super().__init__(f"{wanted.room} is already booked: {existing}")
        self.wanted = wanted
        self.existing = existing


class Schedule:
    def __init__(self) -> None:
        self._by_room: dict[str, list[Booking]] = {}

    def add(self, booking: Booking) -> None:
        """Add a booking, or raise Conflict if the room is taken."""
        taken = self._by_room.setdefault(booking.room, [])
        for existing in taken:
            if booking.overlaps(existing):
                raise Conflict(booking, existing)
        taken.append(booking)
        taken.sort(key=lambda b: b.start)

    def cancel(self, booking: Booking) -> None:
        self._by_room.get(booking.room, []).remove(booking)

    def bookings(self, room: str | None = None) -> list[Booking]:
        """Bookings ordered by room, then start time."""
        rooms = [room] if room is not None else sorted(self._by_room)
        return [b for r in rooms for b in self._by_room.get(r, [])]

    def free_slots(self, room: str, open_at: str, close_at: str) -> list[tuple[int, int]]:
        """Gaps between bookings of room within opening hours, as minutes."""
        start, end = parse_time(open_at), parse_time(close_at)
        slots = []
        cursor = start
        for b in self._by_room.get(room, []):
            if b.end <= start or b.start >= end:
                continue
            if b.start > cursor:
                slots.append((cursor, b.start))
            cursor = max(cursor, b.end)
        if cursor < end:
            slots.append((cursor, end))
        return slots
