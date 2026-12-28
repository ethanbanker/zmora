#!/usr/bin/env python3
"""An agent from outside, with the clients the makers of MCP and A2A publish. It gets a
one-use link and three briefs for the fake model, and nothing else: it finds the rest itself.

Usage: agent_clients.py LINK DONE QUESTION SLOW
Needs: pip install mcp a2a-sdk httpx"""
import asyncio, json, sys, urllib.request

import httpx


def check(what, ok, seen=""):
    print(("ok    " if ok else "WRONG ") + what + ("" if ok else f": {seen}"), flush=True)
    if not ok:
        sys.exit(1)


async def mcp_side(c, done, question, slow, mode):
    from mcp import Client
    from mcp.client.streamable_http import streamable_http_client

    http = httpx.AsyncClient(headers={"Authorization": "Bearer " + c["key"]}, timeout=60)
    async with http, Client(streamable_http_client(c["mcp"], http_client=http), mode=mode) as s:
        names = {t.name for t in (await s.list_tools()).tools}
        check(f"MCP {mode}: speaks {s.protocol_version}, {len(names)} tools", {"start_task", "get_task", "answer_task", "read_file"} <= names, names)

        async def call(name, **a):
            r = await s.call_tool(name, a)
            return r, r.structured_content, r.content[0].text

        r, d, text = await call("start_task", request=done, files=True, request_id="r-" + mode)
        check(f"MCP {mode}: a task done in one call", not r.is_error and d["status"] == "done" and d["files"] == ["out.txt"], text)
        again = (await call("start_task", request=done, files=True, request_id="r-" + mode))[1]
        check(f"MCP {mode}: sent twice it is one task", again["task_id"] == d["task_id"], again)
        check(f"MCP {mode}: its file", (await call("read_file", task_id=d["task_id"], number=0))[2] == "hello\n")
        r, q, text = await call("start_task", request=question)
        check(f"MCP {mode}: it asks", q["status"] == "needs_answer" and "colour" in q["note"], text)
        r, _, text = await call("answer_task", task_id=q["task_id"], text="green", wait_seconds=0)
        check(f"MCP {mode}: it is answered", not r.is_error, text)
        r, w, _ = await call("start_task", request=slow, wait_seconds=0)
        r, w, text = await call("stop_task", task_id=w["task_id"])
        check(f"MCP {mode}: it is stopped", w["status"] == "stopped", text)
        r, _, text = await call("get_task", task_id="t_000000000000")
        check(f"MCP {mode}: a task that is not there is an error it can read", r.is_error and "no such" in text, text)
        r, _, text = await call("start_task", request=done, web=True)
        check(f"MCP {mode}: what it may not do is refused with the reason", r.is_error and "web-read" in text, text)


async def a2a_side(c, done, question, slow):
    from a2a.client import A2ACardResolver, ClientConfig, ClientFactory
    from a2a.client.errors import A2AClientError
    from a2a.types import a2a_pb2 as pb
    from a2a.utils.errors import A2AError

    base = c["a2a"].split("/.well-known/")[0]
    async with httpx.AsyncClient(headers={"Authorization": "Bearer " + c["key"]}, timeout=60) as http:
        card = await A2ACardResolver(http, base).get_agent_card()
        check("A2A: the card", card.supported_interfaces[0].protocol_version == "1.0" and card.capabilities.streaming, card)

        def msg(text, n, **kw):
            return pb.SendMessageRequest(message=pb.Message(message_id=n, role=pb.ROLE_USER, parts=[pb.Part(text=text)], **kw))

        async def run(cl, req):
            return [e async for e in cl.send_message(req)]

        stream = ClientFactory(ClientConfig(httpx_client=http, streaming=True)).create(card)
        ev = await run(stream, msg(done, "m1"))
        kinds = [e.WhichOneof("payload") for e in ev]
        check("A2A: a stream from the task to its end", kinds[0] == "task" and kinds[-1] == "status_update" and ev[-1].status_update.status.state == pb.TASK_STATE_COMPLETED, ev)
        files = [e.artifact_update.artifact for e in ev if e.WhichOneof("payload") == "artifact_update"]
        got = await http.get(next(p.url for a in files for p in a.parts if p.url))
        check("A2A: its file, from the address in the result", got.text == "hello\n", got.text)
        first = ev[0].task

        plain = ClientFactory(ClientConfig(httpx_client=http, streaming=False)).create(card)
        ev = await run(plain, msg(question, "m2"))
        t = ev[-1].task
        check("A2A: without a stream it waits, and asks", t.status.state == pb.TASK_STATE_INPUT_REQUIRED and "colour" in t.status.message.parts[0].text, ev)
        ev = await run(plain, msg("green", "m3", task_id=t.id))
        check("A2A: its question is answered in the same task", ev[-1].task.id == t.id, ev)

        ev = await run(plain, msg("and the rest", "m4", context_id=first.context_id))
        check("A2A: a message goes on in its context as a new task", ev[-1].task.id != first.id and ev[-1].task.context_id == first.context_id, ev)
        lst = await plain.list_tasks(pb.ListTasksRequest(context_id=first.context_id))
        check("A2A: the list of a context", lst.total_size == 2 and len(lst.tasks) == 2, lst)
        for what, make in {"a task that is not there": lambda: plain.get_task(pb.GetTaskRequest(id="t_000000000000")),
                           "a message to a task that ended": lambda: run(plain, msg("more", "m5", task_id=first.id)),
                           "stopping one that ended": lambda: plain.cancel_task(pb.CancelTaskRequest(id=first.id))}.items():
            try:
                x = await make()
                check(f"A2A: {what} is refused", False, x)
            except (A2AError, A2AClientError) as e:
                check(f"A2A: {what} is refused ({type(e).__name__})", True)

        r = pb.SendMessageRequest(message=pb.Message(message_id="m6", role=pb.ROLE_USER, parts=[pb.Part(text=slow)]))
        r.configuration.return_immediately = True
        t = (await run(plain, r))[-1].task
        check("A2A: it answers at once if asked to", t.status.state in (pb.TASK_STATE_SUBMITTED, pb.TASK_STATE_WORKING), t)
        t = await plain.cancel_task(pb.CancelTaskRequest(id=t.id))
        check("A2A: it is stopped", t.status.state == pb.TASK_STATE_CANCELED, t)


async def main(link, done, question, slow):
    print(urllib.request.urlopen(link).read().decode())
    c = json.load(urllib.request.urlopen(urllib.request.Request(link, method="POST")))
    check("the link gives a key", c["key"].startswith("zk_"))
    await a2a_side(c, done, question, slow)
    for mode in ("auto", "legacy"):
        await mcp_side(c, done, question, slow, mode)


asyncio.run(main(*sys.argv[1:]))
