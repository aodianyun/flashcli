"""Shared errors for the standalone test workflow commands."""


class ProfileError(RuntimeError):
    """A selected profile or its required local resource is invalid."""
