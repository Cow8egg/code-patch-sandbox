import sys

from cart.total import total

print(total([int(value) for value in sys.argv[1:]]))
