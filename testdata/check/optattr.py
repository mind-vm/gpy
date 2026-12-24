from dataclasses import dataclass, field
from typing import Optional
@dataclass
class Node:
    v: int
    left: "Node | None" = None
    right: Optional["Node"] = None
    tags: list | None = None
def insert(root: Node | None, v: int) -> Node:
    if root is None:
        return Node(v)
    if v < root.v:
        root.left = insert(root.left, v)
    else:
        root.right = insert(root.right, v)
    return root
r = None
for v in [5, 2, 8, 1]:
    r = insert(r, v)
if r.left is not None and r.left.left:
    print(r.left.left.v)
print(r.left.v, r.right.v)
n = r
while n.left:
    n = n.left
print(n.v)
