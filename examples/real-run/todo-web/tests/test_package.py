import unittest

import app


class PackageTest(unittest.TestCase):
    def test_imports(self):
        self.assertTrue(app.__doc__)


if __name__ == "__main__":
    unittest.main()
