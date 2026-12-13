import unittest

from bookings import Booking, to_csv


class ExportTest(unittest.TestCase):
    def test_header_and_rows(self):
        out = to_csv([Booking.parse("Oak", "09:00", "10:30", "Planning")])
        self.assertEqual(
            out,
            "room,start,end,minutes,title\nOak,09:00,10:30,90,Planning\n",
        )

    def test_empty(self):
        self.assertEqual(to_csv([]), "room,start,end,minutes,title\n")


if __name__ == "__main__":
    unittest.main()
