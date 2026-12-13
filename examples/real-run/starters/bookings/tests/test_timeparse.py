import unittest

from bookings.timeparse import format_time, parse_time


class ParseTimeTest(unittest.TestCase):
    def test_parses_hours_and_minutes(self):
        self.assertEqual(parse_time("09:30"), 570)
        self.assertEqual(parse_time("00:00"), 0)
        self.assertEqual(parse_time("24:00"), 1440)

    def test_rejects_bad_input(self):
        for text in ["9", "9:3", "25:00", "10:60", "ab:cd", "24:01", ""]:
            with self.subTest(text=text), self.assertRaises(ValueError):
                parse_time(text)

    def test_round_trips(self):
        for text in ["00:00", "07:05", "23:59", "24:00"]:
            self.assertEqual(format_time(parse_time(text)), text)


if __name__ == "__main__":
    unittest.main()
