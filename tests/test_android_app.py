"""
The page as the SAND Vault Android app shows it (apps/android).

The app shows this same web interface in a web view and adds one script,
apps/android/app/src/main/assets/sand-bridge.js, which turns the page's
downloads and navigator.share() into messages to native code over an object
the web view injects, `SandAndroid`, and tells the page what other apps sent
to the vault through the phone's share sheet. These tests load the real page with the
real script and play the native side in JavaScript, so a change to how the
page saves or shares a file that the app would no longer catch fails here —
without a phone.

The native side's half of the contract is apps/android/core (Bridge.kt and
Transfers.kt), tested on its own.
"""
import os
import re

import pytest

from conftest import PROJECT_ROOT

pytestmark = pytest.mark.gui

BRIDGE_JS = os.path.join(PROJECT_ROOT, "apps", "android", "app", "src", "main", "assets", "sand-bridge.js")

# What the web view's injected object does, and what the app does with each
# message, reduced to recording it. Chunks are reassembled the way
# Transfers.kt does: in order, decoded from base64.
FAKE_NATIVE = r"""
(() => {
  const native = window.__native = {
    messages: [], files: {}, shared: [], fetched: [], settings: 0,
    // What another app sent to the vault (Inbox.kt): set by a test, then
    // armed by 'take' and forgotten by 'drop', as IncomingShares.kt does.
    incoming: window.__incoming || null, taken: [], dropped: [],
  }
  const listeners = []
  let n = 0
  const reply = (o) => listeners.forEach((fn) => fn({ data: JSON.stringify(o) }))
  const handle = (m) => {
    switch (m.t) {
      case 'begin': {
        const id = 't' + (++n)
        native.files[id] = { name: m.name, mime: m.mime, size: m.size, action: m.action, chunks: [] }
        return reply({ re: m.re, ok: true, id })
      }
      case 'chunk': {
        const f = native.files[m.id]
        if (m.seq !== f.chunks.length) return reply({ re: m.re, ok: false, error: 'out of order' })
        f.chunks.push(atob(m.data))
        return reply({ re: m.re, ok: true })
      }
      case 'end': {
        const f = native.files[m.id]
        f.data = f.chunks.join('')
        f.done = f.data.length === f.size
        return reply({ re: m.re, ok: f.done, id: m.id, name: f.name, error: 'short' })
      }
      case 'share': native.shared.push(m); return reply({ re: m.re, ok: true })
      case 'fetch': native.fetched.push(m); return reply({ re: m.re, ok: true })
      case 'settings': native.settings++; return reply({ re: m.re, ok: true })
      case 'incoming': {
        const w = native.incoming
        return reply({ re: m.re, ok: true, id: w ? w.id : '', items: w ? w.items : [] })
      }
      case 'take': {
        const ok = Boolean(native.incoming) && native.incoming.id === m.id
        if (ok) native.taken.push(m.id)
        return reply({ re: m.re, ok, error: 'those files are no longer waiting to be uploaded' })
      }
      case 'drop': {
        if (native.incoming && native.incoming.id === m.id) native.incoming = null
        native.dropped.push(m.id)
        return reply({ re: m.re, ok: true })
      }
      default: return undefined
    }
  }
  window.SandAndroid = {
    postMessage(text) { const m = JSON.parse(text); native.messages.push(m); setTimeout(() => handle(m), 0) },
    addEventListener(type, fn) { if (type === 'message') listeners.push(fn) },
  }
})()
"""


def _bridge_script(mode="on_phone"):
    with open(BRIDGE_JS, encoding="utf-8") as f:
        js = f.read()
    assert '"__SAND_MODE__"' in js, "PageBridge.kt replaces this placeholder; keep it"
    return js.replace('"__SAND_MODE__"', f'"{mode}"')


@pytest.fixture
def app_page(page, spawn_server, frontend_built):
    if not frontend_built:
        pytest.skip("the React frontend is not built")
    base = spawn_server("android-app")
    page.add_init_script(FAKE_NATIVE)
    page.add_init_script(_bridge_script())
    page.goto(base)
    page.get_by_text("Create your vault").wait_for(timeout=30000)
    return page, base


def test_the_page_knows_it_is_in_the_app(app_page):
    page, _ = app_page
    assert page.evaluate("window.sandApp && window.sandApp.platform") == "android"
    assert page.evaluate("window.sandApp.mode") == "on_phone"
    assert page.evaluate("navigator.canShare({ files: [new File(['x'], 'x.txt')] })") is True


def test_the_lock_screen_offers_the_app_settings_and_every_way_in(app_page):
    page, _ = app_page
    # A phone with no vault yet: create one, or restore one from a kit —
    # which is also how the phone joins a vault running elsewhere.
    page.get_by_text("I have a recovery kit").wait_for()
    page.get_by_text("⚙ App settings").click()
    page.wait_for_function("window.__native.settings === 1")

    # The kit's own dialog — where "the vault is still running on another
    # machine" is ticked once a kit is chosen — opens in the app as in a browser.
    page.get_by_text("I have a recovery kit").click()
    page.get_by_text("Import a recovery kit").first.wait_for()


def test_saving_a_blob_reaches_the_app_in_order(app_page):
    page, _ = app_page
    # Big enough for several chunks, and bytes that are not text.
    result = page.evaluate("""async () => {
      const bytes = new Uint8Array(2 * 1024 * 1024 + 123)
      for (let i = 0; i < bytes.length; i++) bytes[i] = (i * 7919) % 251
      const url = URL.createObjectURL(new Blob([bytes], { type: 'application/pdf' }))
      const a = document.createElement('a')
      a.href = url
      a.download = 'passport.pdf'
      document.body.appendChild(a)
      a.click()
      a.remove()
      const deadline = Date.now() + 15000
      let f
      while (Date.now() < deadline) {
        f = Object.values(window.__native.files).find((x) => x.done)
        if (f) break
        await new Promise((r) => setTimeout(r, 50))
      }
      if (!f) return { error: 'never arrived' }
      let same = f.data.length === bytes.length
      for (let i = 0; same && i < bytes.length; i++) same = f.data.charCodeAt(i) === bytes[i]
      return { name: f.name, mime: f.mime, action: f.action, chunks: f.chunks.length, same }
    }""")
    assert result == {"name": "passport.pdf", "mime": "application/pdf", "action": "save", "chunks": 3, "same": True}


def test_a_download_from_the_server_is_fetched_by_the_app(app_page):
    page, base = app_page
    page.evaluate("""() => {
      const a = document.createElement('a')
      a.href = '/api/folders/zip?token=abc'
      a.download = 'Holiday.zip'
      a.click()
    }""")
    page.wait_for_function("window.__native.fetched.length === 1")
    fetched = page.evaluate("window.__native.fetched[0]")
    assert fetched["url"] == base + "/api/folders/zip?token=abc"
    assert fetched["name"] == "Holiday.zip"


def test_share_stages_every_file_then_opens_the_sheet(app_page):
    page, _ = app_page
    page.evaluate("""() => navigator.share({
      title: 'Two files',
      files: [new File(['first'], 'a.txt', { type: 'text/plain' }), new File([''], 'empty.bin')],
    })""")
    shared = page.evaluate("window.__native.shared")
    files = page.evaluate("window.__native.files")
    assert len(shared) == 1
    assert shared[0]["title"] == "Two files"
    assert [files[i]["name"] for i in shared[0]["ids"]] == ["a.txt", "empty.bin"]
    assert all(files[i]["action"] == "stage" and files[i]["done"] for i in shared[0]["ids"])
    assert files[shared[0]["ids"][0]]["data"] == "first"


def test_the_header_offers_the_app_settings_once_unlocked(app_page, vault_password):
    page, _ = app_page
    boxes = page.locator('input[autocomplete="new-password"]')
    boxes.nth(0).fill(vault_password)
    boxes.nth(1).fill(vault_password)
    page.get_by_text("▶ Create vault").click()
    page.get_by_role("button", name="App settings").click()
    page.wait_for_function("window.__native.settings === 1")


def _create_vault(page, vault_password):
    boxes = page.locator('input[autocomplete="new-password"]')
    boxes.nth(0).fill(vault_password)
    boxes.nth(1).fill(vault_password)
    page.get_by_text("▶ Create vault").click()
    _wait_for_files(page)


def _wait_for_files(page):
    """The vault is open and its files are on screen (the lock screen has an
    App settings button too, so that is no sign of it)."""
    page.get_by_role("button", name="↑ Upload", exact=True).wait_for(timeout=30000)


def _share(page, share):
    """Another app sends something to the vault: the app holds it and says so."""
    page.evaluate("(share) => { window.__native.incoming = share; window.sandApp.shared() }", share)


def test_a_share_from_another_app_is_uploaded_into_the_folder_picked(app_page, vault_password, tmp_path):
    page, base = app_page
    _create_vault(page, vault_password)
    # Somewhere for the parts to go, and a folder to choose.
    for name in ("one", "two", "three"):
        folder = tmp_path / "clouds" / name
        folder.mkdir(parents=True)
        r = page.request.post(f"{base}/api/providers", headers={"Origin": base},
                              data={"kind": "local", "name": name, "options": {"path": str(folder)}})
        assert r.status == 201, r.text()
    r = page.request.post(f"{base}/api/folders", headers={"Origin": base}, data={"path": "/Photos"})
    assert r.ok, r.text()
    page.reload()
    _wait_for_files(page)

    beach = tmp_path / "beach.jpg"
    beach.write_bytes(b"not really a photograph" * 100)
    notes = tmp_path / "notes.txt"
    notes.write_text("from another app")
    _share(page, {"id": "s1", "items": [
        {"name": "beach.jpg", "size": beach.stat().st_size, "mime": "image/jpeg"},
        {"name": "notes.txt", "size": notes.stat().st_size, "mime": "text/plain"},
    ]})

    # The one question a share is asked: which folder.
    page.get_by_text("Save to the vault").wait_for()
    page.get_by_text("2 files,").wait_for()
    assert page.evaluate("window.__native.taken") == []
    page.get_by_role("button", name="Into /Photos").click()

    # Pressing Upload asks the app for the files, then opens a picker — which
    # the app answers with them (MainActivity.onShowFileChooser), played here
    # by the test.
    with page.expect_file_chooser() as chooser:
        page.get_by_role("button", name="↑ Upload here").click()
    assert page.evaluate("window.__native.taken") == ["s1"]
    assert chooser.value.is_multiple()
    chooser.value.set_files([str(beach), str(notes)])

    # From here it is an upload like any other, in the folder that was picked.
    page.get_by_role("button", name=re.compile(r"Upload to \d+ cloud")).click()
    page.get_by_text("Save to the vault").wait_for(state="detached")
    page.get_by_text("beach.jpg").first.wait_for(timeout=30000)
    page.get_by_text("notes.txt").first.wait_for(timeout=30000)
    listed = page.request.get(f"{base}/api/files", params={"path": "/Photos"}).json()
    assert sorted(f["name"] for f in listed["files"]) == ["beach.jpg", "notes.txt"]
    assert page.request.get(f"{base}/api/files", params={"path": "/"}).json()["files"] == []
    # A taken share is the app's to forget, not the page's to drop.
    assert page.evaluate("window.__native.dropped") == []


def test_a_share_waits_for_the_vault_to_open_and_can_be_turned_down(page, spawn_server, frontend_built, vault_password):
    if not frontend_built:
        pytest.skip("the React frontend is not built")
    base = spawn_server("android-share")
    # Shared to the app before it was open: waiting when the page loads.
    page.add_init_script("window.__incoming = { id: 's7', items: [{ name: 'scan.pdf', size: -1, mime: 'application/pdf' }] }")
    page.add_init_script(FAKE_NATIVE)
    page.add_init_script(_bridge_script())
    page.goto(base)
    page.get_by_text("Create your vault").wait_for(timeout=30000)
    # Nothing is asked on the lock screen: there is no folder to choose yet.
    assert page.get_by_text("Save to the vault").count() == 0

    _create_vault(page, vault_password)
    page.get_by_text("Save to the vault").wait_for()
    # A sender that gave no size is named without one.
    page.get_by_text("scan.pdf — shared from another app").wait_for()

    # With no cloud connected there is nowhere for it to go, and the dialog
    # says so rather than taking the file and then refusing it.
    page.get_by_text("Connect a cloud account first").wait_for()
    assert page.get_by_role("button", name="↑ Upload here").is_disabled()

    page.get_by_role("button", name="Cancel").click()
    page.get_by_text("Save to the vault").wait_for(state="detached")
    page.wait_for_function("window.__native.dropped.length === 1")
    assert page.evaluate("window.__native.dropped") == ["s7"]
    assert page.evaluate("window.__native.incoming") is None
    assert page.evaluate("window.__native.taken") == []


def test_a_plain_browser_sees_none_of_it(page, spawn_server, frontend_built):
    if not frontend_built:
        pytest.skip("the React frontend is not built")
    page.goto(spawn_server("plain-browser"))
    page.get_by_text("Create your vault").wait_for(timeout=30000)
    assert page.evaluate("window.sandApp === undefined")
    assert page.get_by_text("⚙ App settings").count() == 0
