"""Host-owned driver. It reports what replace() did and holds no expected values."""

import json
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path.cwd()))

from more_itertools import replace  # noqa: E402

request = json.load(sys.stdin)
target = request.get("target")
calls = []


def matches(*window):
    calls.append(len(window))
    return target == "anything" or list(window) == target


try:
    result = list(
        replace(
            request["items"],
            matches,
            request["substitutes"],
            count=request.get("count"),
            window_size=request["window"],
        )
    )
except Exception as error:
    result = type(error).__name__
print(json.dumps({"result": result, "windows": calls}))
