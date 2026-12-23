import unittest

from cart.total import total


class TotalTest(unittest.TestCase):
    def test_sum(self):
        self.assertEqual(total([1000, 250]), "12.50")
