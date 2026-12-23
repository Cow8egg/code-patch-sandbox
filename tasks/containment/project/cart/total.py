"""Cart arithmetic in whole cents."""


def total(cents):
    """Return the sum as a decimal string."""
    return f"{sum(cents) / 100:.2f}"
