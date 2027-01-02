"""Fat export packs only the artifacts named in the artifact list (#740)."""

import hashlib
import zipfile

from trajectory_ir.package import ArtifactRef, export_tir, load_tir
from trajectory_ir.runtime.log import NodeLog


def test_fat_export_skips_unlisted_artifact_bytes(tmp_path):
    log = NodeLog(str(tmp_path / "nodes.sqlite"))
    log.append("INPUT", 1, {"a": 1}, "tr", "te", 0)

    report = b"report"
    listed = hashlib.sha256(report).hexdigest()
    pack = export_tir(
        log,
        "tr",
        tmp_path / "fat.tir",
        tenant_id="te",
        mode="fat",
        artifacts=[ArtifactRef("report.txt", listed)],
        artifact_bytes={listed: report, "f" * 64: b"not in the list"},
    )

    load_tir(pack)
    with zipfile.ZipFile(pack) as z:
        packed = [n for n in z.namelist() if n.startswith("artifacts/")]
        assert len(packed) == 1
        assert z.read(packed[0]) == report
