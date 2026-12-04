# ChemAssistent setup: run this cell by hand before the cells below; the assistant never runs it.
# It prepares what the assistant's kernel had for every snippet: chemotion_api of the release this
# conversation used, `instance` logged in to the ELN with your API token, and `exchange`.
import mimetypes
import os
import sys
import types
from getpass import getpass
from pathlib import Path

ELN_URL = __ELN_URL__
VERIFY_TLS = __VERIFY_TLS__
# chemotion_api as ChemAssistent installed it on this Jupyter server (pip --target per release).
RELEASE_DIR = os.path.expanduser(__RELEASE_DIR__)

if RELEASE_DIR and os.path.isdir(RELEASE_DIR):
    if RELEASE_DIR not in sys.path:
        sys.path.insert(0, RELEASE_DIR)
else:
    print(f"{RELEASE_DIR or 'The release folder'} is missing: using the chemotion_api installed in this kernel, if any.")

try:
    import magic  # noqa: F401  (python-magic needs libmagic)
except ImportError:
    # A stand-in that guesses the MIME type from the file name, as ChemAssistent's kernel does.
    class _Magic:
        def __init__(self, mime=False, **_options):
            self.mime = mime

        def from_file(self, filename):
            guessed, _ = mimetypes.guess_type(os.fspath(filename))
            return guessed or ("application/octet-stream" if self.mime else "data")

        def from_buffer(self, _buffer):
            return "application/octet-stream" if self.mime else "data"

    _magic = types.ModuleType("magic")
    _magic.Magic = _Magic
    _magic.from_file = lambda f, mime=False: _Magic(mime).from_file(f)
    _magic.from_buffer = lambda b, mime=False: _Magic(mime).from_buffer(b)
    sys.modules["magic"] = _magic

from chemotion_api import Instance

# The API token is asked for here and never stored in this notebook (create one in the ELN's
# account settings).
instance = Instance(ELN_URL, verify_ssl=VERIFY_TLS).test_connection()
instance.login_token(getpass("Chemotion API token: ").strip())
if instance._con.get("/api/v1/users/current.json").status_code != 200:
    raise PermissionError("The ELN refused the API token.")
print(f"Logged in to {ELN_URL}.")

# The conversation's exchange folder: the folder of this notebook (its copy in JupyterLab).
exchange = Path.cwd()
