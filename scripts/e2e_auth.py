"""Attach the disposable e2e account to urllib requests."""
import base64
import os


def add_auth(request):
    credentials = os.environ.get("JARPILOT_E2E_USERPASS")
    if credentials:
        encoded = base64.b64encode(credentials.encode()).decode()
        request.add_header("Authorization", "Basic " + encoded)
