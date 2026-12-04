"""Merge a Dependabot PR only when its entire diff is one stable shared CI update."""

import json
import os
import re
import subprocess
from urllib.parse import urlencode

UPSTREAM = "repos/kettarry/.github"
MANIFEST = ".github/actions/shared-ci/action.yml"
NUMBER = r"(?:0|[1-9][0-9]*)"
PIN = re.compile(
    r"    - uses: kettarry/\.github/actions/ci@([0-9a-f]{40})"
    rf" # (v{NUMBER}\.{NUMBER}\.{NUMBER})"
)


def gh(*args):
    return json.loads(subprocess.check_output(["gh", *args], text=True))


def tag_commit(tag):
    obj = gh("api", f"{UPSTREAM}/git/ref/tags/{tag}")["object"]
    while obj["type"] == "tag":
        obj = gh("api", f"{UPSTREAM}/git/tags/{obj['sha']}")["object"]
    return obj["sha"] if obj["type"] == "commit" else None


def eligible(files):
    if len(files) != 1:
        return False
    file = files[0]
    if (file["filename"], file["status"], file["deletions"], file["additions"]) != (
        MANIFEST, "modified", 1, 1
    ):
        return False
    lines = file.get("patch", "").splitlines()
    pins = []
    for sign in ("-", "+"):
        changes = [line[1:] for line in lines if line.startswith(sign)]
        match = PIN.fullmatch(changes[0]) if len(changes) == 1 else None
        if not match:
            return False
        sha, tag = match.groups()
        pins.append((sha, tag, tuple(map(int, tag[1:].split(".")))))
    (old_sha, old_tag, old), (new_sha, new_tag, new) = pins
    return (old_sha != new_sha and old[0] == new[0] and old < new
            and tag_commit(old_tag) == old_sha and tag_commit(new_tag) == new_sha)


def consider(repo, pr, run_sha):
    head = pr["head"]
    sha = head["sha"]
    if (pr["user"]["login"] != "dependabot[bot]" or pr["draft"]
            or not head["repo"] or head["repo"]["full_name"] != repo
            or not head["ref"].startswith("dependabot/github_actions/")
            or (run_sha and sha != run_sha)):
        return
    base = pr["base"]["sha"]
    files = gh("api", f"repos/{repo}/compare/{base}...{sha}")["files"]
    if not eligible(files):
        return

    number = str(pr["number"])
    state = gh("pr", "view", number, "--json", "baseRefName,headRefOid,isDraft,state,mergeStateStatus")
    if (state["headRefOid"] != sha or state["state"] != "OPEN" or state["isDraft"]
            or state["baseRefName"] != "main" or state["mergeStateStatus"] != "CLEAN"):
        return
    checks = gh("pr", "checks", number, "--json", "bucket,workflow")
    if not any(check["workflow"] == "CI" and check["bucket"] == "pass" for check in checks):
        return
    if not all(check["bucket"] in ("pass", "skipping") for check in checks):
        return
    result = gh("api", "--method", "PUT", f"repos/{repo}/pulls/{number}/merge",
                "-f", f"sha={sha}", "-f", "merge_method=merge")
    if not result["merged"]:
        raise SystemExit(result["message"])
    print(f"Merged PR #{number} at {sha}.")


def main():
    repo = os.environ["GH_REPO"]
    branch = os.environ.get("RUN_BRANCH")
    query = {"base": "main", "state": "open", "per_page": 100}
    if branch:
        query["head"] = f"{repo.split('/')[0]}:{branch}"
    pages = gh("api", "--paginate", "--slurp", f"repos/{repo}/pulls?{urlencode(query)}")
    for page in pages:
        for pr in page:
            consider(repo, pr, os.environ.get("RUN_SHA"))


if __name__ == "__main__":
    main()
