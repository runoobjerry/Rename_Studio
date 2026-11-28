"""Check the shared fixture and Go rule catalog against the Python baseline."""

import argparse
import json
from pathlib import Path
import sys


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reference", type=Path, help="root of the fixed Python reference checkout")
    args = parser.parse_args()
    if sys.version_info < (3, 12):
        parser.error("use Python 3.12 or newer with the baseline dependencies installed")

    sys.dont_write_bytecode = True
    sys.path.insert(0, str(args.reference.resolve() / "backend"))
    from pydantic import ValidationError

    from app.api.dependencies import get_rule_registry
    from app.core.errors import RuleConfigurationError
    from app.rules.base import RuleContext
    from app.schemas.rename_input import RenamePreviewInput
    from app.services.rename.rename_engine import RenameEngine

    testdata = Path(__file__).resolve().parent
    cases = json.loads((testdata / "compatibility.json").read_text(encoding="utf-8"))
    want_definitions = json.loads((testdata.parent / "builtin.json").read_text(encoding="utf-8"))
    registry = get_rule_registry()
    definitions = [definition.model_dump() for definition in registry.definitions()]
    if definitions != want_definitions:
        raise SystemExit("Python and Go rule definitions differ")
    for actual, expected in zip(definitions, want_definitions, strict=True):
        if list(actual["config_schema"]["properties"]) != list(expected["config_schema"]["properties"]):
            raise SystemExit(f"Field order differs for {actual['type']}")

    engine = RenameEngine(registry)
    failed = []
    for case in cases:
        names = case["items"]
        body = {"file_ids": [str(i) for i in range(max(1, len(names)))]}
        if "rules" in case:
            body["rules"] = case["rules"]
        try:
            request = RenamePreviewInput.model_validate(body)
            chain = engine.prepare_rules(request.rules)
            outcome = {"want": [
                engine.apply_prepared(name, chain, RuleContext(str(i), i, len(names), i in case.get("dirs", [])))
                for i, name in enumerate(names)
            ]}
        except ValidationError as error:
            outcome = {"error": {"code": "REQUEST_VALIDATION_ERROR", "issues": [e["type"] for e in error.errors()]}}
        except RuleConfigurationError as error:
            details = {key: value for key, value in error.details.items() if key != "errors"}
            if "errors" in error.details:
                details["issues"] = [e["type"] for e in error.details["errors"]]
            outcome = {"error": {"code": error.code, **details}}

        expected = {key: case[key] for key in ("want", "error") if key in case}
        if outcome != expected:
            failed.append(case["id"])
            print(f"{case['id']}: got {outcome!r}, expected {expected!r}", file=sys.stderr)
    if failed:
        raise SystemExit(f"{len(failed)} of {len(cases)} Python rule cases failed")
    print(f"{len(cases)} Python rule cases and {len(definitions)} definitions matched")


if __name__ == "__main__":
    main()
