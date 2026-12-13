"""Times of day as minutes after midnight."""

MINUTES_PER_DAY = 24 * 60


def parse_time(text: str) -> int:
    """Parse "HH:MM" (24-hour clock) into minutes after midnight.

    "24:00" is accepted as the end of the day.
    """
    hours, sep, minutes = text.strip().partition(":")
    if not sep or not hours.isdigit() or not minutes.isdigit() or len(minutes) != 2:
        raise ValueError(f"not a time of day: {text!r}")
    value = int(hours) * 60 + int(minutes)
    if int(minutes) >= 60 or value > MINUTES_PER_DAY:
        raise ValueError(f"not a time of day: {text!r}")
    return value


def format_time(minutes: int) -> str:
    """Format minutes after midnight as "HH:MM"."""
    if not 0 <= minutes <= MINUTES_PER_DAY:
        raise ValueError(f"out of range: {minutes}")
    return f"{minutes // 60:02d}:{minutes % 60:02d}"
