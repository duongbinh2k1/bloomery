import unittest

from bookings import Booking, Conflict, Schedule


class ScheduleTest(unittest.TestCase):
    def setUp(self):
        self.s = Schedule()
        self.s.add(Booking.parse("Oak", "09:00", "10:00", "Standup"))
        self.s.add(Booking.parse("Oak", "13:00", "14:00", "Review"))
        self.s.add(Booking.parse("Elm", "09:00", "11:00", "Interview"))

    def test_refuses_overlap(self):
        with self.assertRaises(Conflict) as cm:
            self.s.add(Booking.parse("Oak", "09:30", "10:30"))
        self.assertIn("Standup", str(cm.exception))

    def test_bookings_sorted_by_room_then_start(self):
        self.s.add(Booking.parse("Oak", "11:00", "12:00", "Lunch talk"))
        titles = [b.title for b in self.s.bookings()]
        self.assertEqual(titles, ["Interview", "Standup", "Lunch talk", "Review"])

    def test_cancel_frees_the_room(self):
        standup = self.s.bookings("Oak")[0]
        self.s.cancel(standup)
        self.s.add(Booking.parse("Oak", "09:30", "10:30"))

    def test_free_slots(self):
        self.assertEqual(
            self.s.free_slots("Oak", "08:00", "18:00"),
            [(480, 540), (600, 780), (840, 1080)],
        )
        self.assertEqual(self.s.free_slots("Ash", "08:00", "09:00"), [(480, 540)])


if __name__ == "__main__":
    unittest.main()
