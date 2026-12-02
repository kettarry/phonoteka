from collections import Counter
from itertools import zip_longest


def balanced(groups, key=lambda value: value):
    """Prioritize shared recordings, then take turns across people's results."""
    unique_groups = []
    frequency = Counter()
    for group in groups:
        unique = {}
        for result in group:
            unique.setdefault(key(result), result)
        frequency.update(unique.keys())
        unique_groups.append(unique.values())

    ordered = {}
    for batch in zip_longest(*unique_groups):
        for result in batch:
            if result is not None:
                ordered.setdefault(key(result), result)
    return [ordered[k] for k in sorted(ordered, key=frequency.get, reverse=True)]
