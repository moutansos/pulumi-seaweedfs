#!/usr/bin/env python3
"""Fill in the POM metadata that pulumi-java leaves empty for packages not
published by Pulumi, and ship LICENSE in the jar.

Usage: java-package.py <copy of sdk/java/build.gradle>

Every replacement must match exactly once, so a codegen change fails the build
instead of publishing an incomplete POM.
"""
import sys

REPO = "github.com/moutansos/pulumi-seaweedfs"

REPLACEMENTS = [
    ('inceptionYear = ""', 'inceptionYear = "2026"'),
    ('                name = ""\n                packaging = "jar"',
     '                name = "pulumi-seaweedfs"\n                packaging = "jar"'),
    (f'connection = "git@{REPO}.git"\n',
     f'connection = "scm:git:https://{REPO}.git"\n'),
    (f'developerConnection = "git@{REPO}.git"',
     f'developerConnection = "scm:git:ssh://git@{REPO}.git"'),
    ('                        name = ""\n                        url = ""',
     '                        name = "MIT"\n                        url = "https://opensource.org/licenses/MIT"'),
    ('                        id = ""\n                        name = ""\n                        email = ""',
     '                        id = "moutansos"\n                        name = "moutansos"\n'
     f'                        url = "https://github.com/moutansos"'),
]

path = sys.argv[1]
with open(path) as f:
    text = f.read()
for old, new in REPLACEMENTS:
    count = text.count(old)
    if count != 1:
        sys.exit(f"{path}: expected one {old!r}, found {count}")
    text = text.replace(old, new)
text += """
jar {
    from(rootProject.file("LICENSE")) {
        into "META-INF"
    }
}
"""
with open(path, "w") as f:
    f.write(text)
