"""A booking of one room for part of a day."""

from dataclasses import dataclass

from bookings.timeparse import format_time, parse_time


class InvalidBooking(ValueError):
    """A booking that cannot exist (empty room, end before start...)."""


@dataclass(frozen=True)
class Booking:
    room: str
    start: int  # minutes after midnight
    end: int
    title: str = ""

    def __post_init__(self) -> None:
        if not self.room.strip():
            raise InvalidBooking("a booking needs a room")
        if self.end <= self.start:
            raise InvalidBooking(
                f"{self.room}: ends at {format_time(self.end)}, "
                f"before it starts at {format_time(self.start)}"
            )

    @classmethod
    def parse(cls, room: str, start: str, end: str, title: str = "") -> "Booking":
        return cls(room=room, start=parse_time(start), end=parse_time(end), title=title)

    @property
    def minutes(self) -> int:
        return self.end - self.start

    def overlaps(self, other: "Booking") -> bool:
        """Whether both bookings hold the same room at the same time."""
        return (
            self.room == other.room
            and self.start <= other.end
            and other.start <= self.end
        )

    def __str__(self) -> str:
        span = f"{format_time(self.start)}-{format_time(self.end)}"
        return f"{self.room} {span} {self.title}".rstrip()
