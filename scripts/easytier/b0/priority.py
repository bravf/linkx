"""Check the current LinkX address-selection rules without touching the client."""
import json
from pathlib import Path
import subprocess
import tempfile

lab = Path(__file__).resolve().parent
client = lab.parents[2] / "apps/direct"
overlay_file = client / "b0_priority_test.go"
if overlay_file.exists():
    raise SystemExit(f"refusing to shadow {overlay_file}")
with tempfile.TemporaryDirectory() as temp:
    overlay = Path(temp) / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {
        str(overlay_file): str(lab / "priority_test.go"),
    }}), encoding="utf-8")
    subprocess.run([
        "go", "test", "-overlay", str(overlay), "-count=1", "-v", "-run",
        "^Test(B0OriginalAddressPriority|LocalRankAndPortSelection|ProtectedIPAndOverlappingSubnet|"
        "DomainOrderAndAuthorization|ProtocolPrecedence|ReviewRank|ReviewWild|ReviewPort|"
        "ReviewDoubleReady|OriginalLocalRequiresFreePort|OriginalOptInBoundToCurrentService|"
        "AccessPreferenceAndDemand|AutoGrantLifecycle|PrivateRangeExcludesLocal|MixedProtocolsPermissions)$",
        ".",
    ], cwd=client, check=True)
