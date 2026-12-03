"""The pip package (pyproject.toml) maps the source tree to `chemassistent`;
only the wrapper of the headless Go program goes into it (headless.py, the
config reader it uses and its keyring access), not the evals and tests next to it."""
from setuptools import setup
from setuptools.command.build_py import build_py

# headless.py and what it imports. A new import there must be added here.
PACKAGE_MODULES = {"__init__", "headless", "config", "keystore"}


class BuildPy(build_py):
    def find_package_modules(self, package, package_dir):
        return [module for module in super().find_package_modules(package, package_dir)
                if package != "chemassistent" or module[1] in PACKAGE_MODULES]


setup(cmdclass={"build_py": BuildPy})
