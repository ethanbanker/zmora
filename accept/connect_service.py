# An MCP server that wants a sign-in, made with the SDK the protocol publishes (mcp 2.x), and
# with a page that asks the person. Used by connect.py. Usage: connect_service.py PORT
import secrets, sys, time
import uvicorn
from starlette.responses import HTMLResponse, RedirectResponse
from mcp.server.auth.provider import AccessToken, AuthorizationCode, RefreshToken, construct_redirect_uri
from mcp.server.auth.settings import AuthSettings, ClientRegistrationOptions, RevocationOptions
from mcp.server.mcpserver import MCPServer
from mcp.shared.auth import OAuthToken
from mcp_types import ToolAnnotations

me = f"http://localhost:{sys.argv[1]}"

class Who:
    clients, asks, codes, tokens, renews = {}, {}, {}, {}, {}
    async def get_client(self, id): return self.clients.get(id)
    async def register_client(self, c): self.clients[c.client_id] = c
    async def authorize(self, c, p):
        t = secrets.token_urlsafe(24); self.asks[t] = (c, p); return f"{me}/allow?t={t}"
    async def load_authorization_code(self, c, code): return self.codes.get(code)
    def give(self, c, scopes, resource):
        a, r = "signed-" + secrets.token_urlsafe(24), "again-" + secrets.token_urlsafe(24)
        self.tokens[a] = AccessToken(token=a, client_id=c.client_id, scopes=scopes, expires_at=int(time.time()) + 3600, resource=resource)
        self.renews[r] = RefreshToken(token=r, client_id=c.client_id, scopes=scopes, resource=resource)
        return OAuthToken(access_token=a, refresh_token=r, token_type="Bearer", expires_in=30, scope=" ".join(scopes))
    async def exchange_authorization_code(self, c, code): del self.codes[code.code]; return self.give(c, code.scopes, code.resource)
    async def load_refresh_token(self, c, t): return self.renews.get(t)
    async def exchange_refresh_token(self, c, t, scopes): del self.renews[t.token]; print("renewed", flush=True); return self.give(c, scopes or t.scopes, t.resource)
    async def load_access_token(self, t): return self.tokens.get(t)
    async def revoke_token(self, t): self.tokens.pop(t.token, None); self.renews.pop(t.token, None); print("revoked", flush=True)

who = Who()
s = MCPServer("Orders", auth_server_provider=who, auth=AuthSettings(issuer_url=me, resource_server_url=me + "/mcp", validate_token_resource=True, required_scopes=["orders"],
    client_registration_options=ClientRegistrationOptions(enabled=True, valid_scopes=["orders"]), revocation_options=RevocationOptions(enabled=True)))

@s.tool(annotations=ToolAnnotations(read_only_hint=True))
def find_order(words: str) -> str:
    """Find an order by words."""
    print("found", words, flush=True)
    return f"Order 77, {words}, comes on Tuesday"

@s.custom_route("/allow", methods=["GET", "POST"])
async def allow(r):
    c, p = who.asks[r.query_params["t"]]
    if r.method == "GET":
        return HTMLResponse(f"<title>Orders</title><h1>Let {c.client_name} read your orders?</h1><form method=post><button name=a value=yes>Allow</button> <button name=a value=no>No</button></form>")
    del who.asks[r.query_params["t"]]
    if (await r.form())["a"] != "yes":
        return RedirectResponse(construct_redirect_uri(str(p.redirect_uri), error="access_denied", state=p.state, iss=me), 302)
    code = secrets.token_urlsafe(24)
    who.codes[code] = AuthorizationCode(code=code, scopes=p.scopes or ["orders"], expires_at=time.time() + 60, client_id=c.client_id, code_challenge=p.code_challenge,
        redirect_uri=p.redirect_uri, redirect_uri_provided_explicitly=p.redirect_uri_provided_explicitly, resource=p.resource)
    return RedirectResponse(construct_redirect_uri(str(p.redirect_uri), code=code, state=p.state, iss=me), 302)

uvicorn.run(s.streamable_http_app(), host="127.0.0.1", port=int(sys.argv[1]), log_level="warning")
