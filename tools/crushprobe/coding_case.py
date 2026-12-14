"""Create the isolated two-step coding fixture used by the Crush probe."""

import json
import sys
from pathlib import Path


_CHECKER = '''\
import ast
from pathlib import Path
import sys


def valid_add(path):
    try:
        tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
    except (OSError, UnicodeError, SyntaxError, ValueError):
        return False

    if not isinstance(tree, ast.Module) or len(tree.body) != 1:
        return False
    function = tree.body[0]
    if not isinstance(function, ast.FunctionDef) or function.name != "add":
        return False
    if function.decorator_list or function.returns is not None or function.type_comment is not None:
        return False
    if getattr(function, "type_params", ()):
        return False

    arguments = function.args
    if [argument.arg for argument in arguments.args] != ["a", "b"]:
        return False
    if any(argument.annotation is not None or argument.type_comment is not None for argument in arguments.args):
        return False
    if (
        arguments.posonlyargs
        or arguments.vararg is not None
        or arguments.kwonlyargs
        or arguments.kwarg is not None
        or arguments.defaults
        or arguments.kw_defaults
    ):
        return False
    if len(function.body) != 1 or not isinstance(function.body[0], ast.Return):
        return False

    expression = function.body[0].value
    return (
        isinstance(expression, ast.BinOp)
        and isinstance(expression.left, ast.Name)
        and expression.left.id == "a"
        and isinstance(expression.left.ctx, ast.Load)
        and isinstance(expression.op, ast.Add)
        and isinstance(expression.right, ast.Name)
        and expression.right.id == "b"
        and isinstance(expression.right.ctx, ast.Load)
    )


status = "GREEN" if valid_add(Path("calc.py")) else "RED"
print(status)
with Path("checks.log").open("a", encoding="utf-8") as log:
    log.write(status + "\\n")
sys.exit(0 if status == "GREEN" else 1)
'''


def setup(root: Path, workspace: Path) -> None:
    """Write a deterministic workflow, command policy, and coding workspace."""
    root.mkdir(parents=True, exist_ok=True)
    workspace.mkdir(parents=True, exist_ok=True)

    check_command = [str(Path(sys.executable).resolve()), "-I", "-S", "check.py"]
    workflow = {
        "schema_version": 1,
        "start": "plan",
        "steps": [
            "Repair calc.add so it returns a + b.",
            "Verify calc.add and leave the correct implementation unchanged.",
        ],
        "nodes": [
            {"id": "plan", "kind": "plan", "prompt": "Plan a minimal repair, then verify it without further edits."},
            {"id": "split", "kind": "split", "prompt": "Use the two configured steps in order: repair, then verify without editing."},
            {"id": "explore", "kind": "agent", "prompt": "Inspect calc.py. Report the current behavior. Do not edit files."},
            {
                "id": "test",
                "kind": "command",
                "prompt": "Run the checker and report its exact RED or GREEN result. Continue after RED.",
                "argv": check_command,
                "on_failure": "continue",
                "timeout_ms": 10000,
            },
            {
                "id": "work",
                "kind": "agent",
                "prompt": "For step 1, make add(a, b) return a + b. For step 2, leave the correct calc.py unchanged. Edit no other file.",
            },
            {
                "id": "verify",
                "kind": "command",
                "prompt": "Run the checker and report its exact result. The result must be GREEN.",
                "argv": check_command,
                "on_failure": "stop",
                "timeout_ms": 10000,
            },
            {"id": "review", "kind": "agent", "prompt": "Review calc.py and the checker results. Report issues without editing files."},
            {"id": "summary", "kind": "agent", "prompt": "Summarize the repair and verification results briefly. Do not edit files."},
            {"id": "step_end", "kind": "step_end"},
            {"id": "finish", "kind": "finish"},
        ],
        "edges": [
            {"from": "plan", "to": "split", "when": "next"},
            {"from": "split", "to": "explore", "when": "next"},
            {"from": "explore", "to": "test", "when": "next"},
            {"from": "test", "to": "work", "when": "next"},
            {"from": "work", "to": "verify", "when": "next"},
            {"from": "verify", "to": "review", "when": "next"},
            {"from": "review", "to": "summary", "when": "next"},
            {"from": "summary", "to": "step_end", "when": "next"},
            {"from": "step_end", "to": "explore", "when": "more_steps"},
            {"from": "step_end", "to": "finish", "when": "done"},
        ],
    }
    command_policy = [check_command]

    (root / "workflow.json").write_text(json.dumps(workflow, indent=2) + "\n", encoding="utf-8")
    (root / "commands.json").write_text(json.dumps(command_policy, indent=2) + "\n", encoding="utf-8")
    (workspace / "calc.py").write_text("def add(a, b):\n    return a - b\n", encoding="utf-8")
    (workspace / "check.py").write_text(_CHECKER, encoding="utf-8")
