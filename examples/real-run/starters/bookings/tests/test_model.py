import unittest

from bookings.model import Booking, InvalidBooking


class BookingTest(unittest.TestCase):
    def test_parse(self):
        b = Booking.parse("Oak", "09:00", "10:30", "Planning")
        self.assertEqual((b.start, b.end, b.minutes), (540, 630, 90))
        self.assertEqual(str(b), "Oak 09:00-10:30 Planning")

    def test_rejects_end_before_start(self):
        with self.assertRaises(InvalidBooking):
            Booking.parse("Oak", "10:00", "09:00")
        with self.assertRaises(InvalidBooking):
            Booking.parse("Oak", "10:00", "10:00")

    def test_rejects_empty_room(self):
        with self.assertRaises(InvalidBooking):
            Booking.parse(" ", "09:00", "10:00")

    def test_overlap_in_same_room(self):
        a = Booking.parse("Oak", "09:00", "10:00")
        self.assertTrue(a.overlaps(Booking.parse("Oak", "09:30", "10:30")))
        self.assertTrue(a.overlaps(Booking.parse("Oak", "08:00", "12:00")))
        self.assertFalse(a.overlaps(Booking.parse("Oak", "11:00", "12:00")))

    def test_other_rooms_never_overlap(self):
        a = Booking.parse("Oak", "09:00", "10:00")
        self.assertFalse(a.overlaps(Booking.parse("Elm", "09:00", "10:00")))


if __name__ == "__main__":
    unittest.main()
