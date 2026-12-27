// What someone sees when they open an invite link in a browser. The token is in
// the link's fragment, which browsers never send, so only the page itself sees it.
// An invite code is "<group>-<secret>"; internal/app/groups.go takes it apart.
// Colours and the seat match webui/app/assets/css/main.css.
const DOWNLOAD = "https://github.com/squall-chua/p2p-hls/releases/latest/download/"; // names: release.yml
// The server built into the app (internal/app/groups.go). Its invites work as a bare
// code; one for any other server has to say where that is.
const APP_SERVER = "p2p-hls-signaling.squallchua.workers.dev";

const page = (nonce: string) => `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<meta name="robots" content="noindex">
<title>Join a group on P2P HLS</title>
<style nonce="${nonce}">
  :root { color-scheme: dark; --bg: #0f1a17; --box: #1a2b26; --seat: #253a34; --cushion: #3c514a; --head: #f4f8f1; --text: #d3dfd9; --muted: #9db4ab; --accent: #ffc22e; --on: #361f05; --hover: #ffd056; }
  @media (prefers-color-scheme: light) { :root { color-scheme: light; --bg: #f1f5f2; --box: #fff; --seat: #d8e4de; --cushion: #c0cdc7; --head: #10201c; --text: #263a34; --muted: #4a6158; --accent: #17594a; --on: #fff; --hover: #10473a; } }
  * { box-sizing: border-box; margin: 0; }
  body { font: 1rem/1.5 system-ui, sans-serif; background: var(--bg); color: var(--text); min-height: 100vh; display: grid; align-content: center; gap: 2rem; padding: 2rem 1.5rem; }
  main, .row { width: 100%; max-width: 33rem; margin: 0 auto; }
  .row { display: flex; align-items: flex-end; gap: 1.5rem; padding-left: .5rem; }
  .seat { --s: 3.75rem; position: relative; width: var(--s); height: calc(var(--s) * 1.125); border-radius: 42% 42% 16% 16% / 38% 38% 14% 14%; background: var(--seat); }
  .seat::after { content: ""; position: absolute; left: -7%; right: -7%; bottom: 0; height: 30%; border-radius: 30% / 50%; background: var(--cushion); }
  .yours { --s: 7rem; background: #ffc22e; }
  .yours::after { background: #ffe08a; }
  h1 { font-size: 1.875rem; line-height: 1.2; color: var(--head); text-wrap: balance; }
  .lead { margin: .5rem 0 2rem; color: var(--muted); }
  ol { list-style: none; padding: 0; counter-reset: n; display: grid; gap: 1.5rem; }
  li { counter-increment: n; display: grid; grid-template-columns: 2rem 1fr; gap: 0 .5rem; }
  li::before { content: counter(n); font-weight: 700; font-size: 1.125rem; color: var(--accent); }
  h2 { font-size: 1.125rem; color: var(--head); }
  li p { color: var(--muted); }
  .btn { display: inline-block; margin-top: .75rem; font: inherit; font-weight: 700; padding: .5rem 1rem; border-radius: .5rem; border: 0; cursor: pointer; text-decoration: none; background: var(--accent); color: var(--on); }
  .btn:hover { background: var(--hover); }
  code { display: block; margin-top: .75rem; padding: .5rem .75rem; border-radius: .5rem; background: var(--box); color: var(--head); font-size: 1rem; overflow-wrap: anywhere; }
  .others { display: flex; flex-wrap: wrap; gap: .25rem 1rem; margin-top: .75rem; }
  a { color: var(--accent); }
  :focus-visible { outline: 2px solid var(--head); outline-offset: 2px; }
  [hidden] { display: none !important; }
</style>
<div class="row" aria-hidden="true"><span class="seat"></span><span class="seat yours"></span><span class="seat"></span></div>
<main id="invited">
  <h1>Join a group on P2P HLS</h1>
  <p class="lead">Someone invited you to watch videos together. Setting up the app takes about two minutes.</p>
  <ol>
    <li><div>
      <h2>Get the app</h2>
      <p id="how">Choose the download for your computer.</p>
      <a id="get" class="btn" hidden rel="noreferrer"></a>
      <p class="others" id="others">
        <a data-os="win" href="${DOWNLOAD}P2P-HLS-Windows.zip" rel="noreferrer">Windows</a>
        <a data-os="mac" href="${DOWNLOAD}P2P-HLS-macOS-AppleSilicon.tar.gz" rel="noreferrer">Mac (Apple chip)</a>
        <a href="${DOWNLOAD}P2P-HLS-macOS-Intel.tar.gz" rel="noreferrer">Mac (Intel)</a>
        <a data-os="linux" href="${DOWNLOAD}P2P-HLS-Linux-x64.tar.gz" rel="noreferrer">Linux</a>
      </p>
    </div></li>
    <li><div>
      <h2>Copy your invite</h2>
      <p>It works for one person, so keep it to yourself.</p>
      <code id="code"></code>
      <button id="copy" class="btn">Copy invite</button> <span id="status" role="status"></span>
    </div></li>
    <li><div>
      <h2>Paste it in the app</h2>
      <p>The app opens and asks for it. Add your name, and you're in.</p>
    </div></li>
  </ol>
</main>
<main id="broken" hidden>
  <h1>This link is missing its last part</h1>
  <p class="lead">Ask for the invite again, and make sure you open or copy all of it, including everything after the # sign.</p>
</main>
<script nonce="${nonce}">
  const $ = (id) => document.getElementById(id);
  if (location.hash.length < 2) { $("invited").hidden = true; $("broken").hidden = false; }
  const how = {
    win: ["Download for Windows", "Extract the whole zip, then open P2P-HLS. If Windows says it protected your PC, choose More info, then Run anyway: the app isn't signed yet."],
    mac: ["Download for Mac", "This one is for Macs with an Apple chip. Extract it and open p2p-hls. The first time, macOS blocks it: allow it in System Settings, under Privacy & Security."],
    linux: ["Download for Linux", "Extract it and run p2p-hls."],
  };
  const ua = navigator.userAgent;
  const os = /Android|iPhone|iPad/.test(ua) ? "phone" : /Windows/.test(ua) ? "win" : /Mac/.test(ua) ? "mac" : /Linux/.test(ua) ? "linux" : "";
  if (os === "phone") $("how").textContent = "P2P HLS runs on Windows, Mac and Linux. Open this link on your computer.";
  if (how[os]) {
    $("get").textContent = how[os][0];
    const link = document.querySelector("[data-os=" + os + "]");
    $("get").href = link.href;
    link.hidden = true;
    $("get").hidden = false;
    $("how").textContent = how[os][1];
    $("others").prepend("Other computers: ");
  }
  const group = location.pathname.split("/").at(-2);
  const invite = location.host === "${APP_SERVER}" ? (group && group + "-") + location.hash.slice(1) : location.href;
  $("code").textContent = invite;
  $("copy").onclick = () => navigator.clipboard.writeText(invite).then(
    () => { $("status").textContent = "Copied"; },
    () => { $("status").textContent = "Select the text above and copy it."; });
</script>
`;

export function joinPage(): Response {
  const nonce = crypto.randomUUID();
  return new Response(page(nonce), {
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Content-Security-Policy": `default-src 'none'; style-src 'nonce-${nonce}'; script-src 'nonce-${nonce}'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`,
      "Referrer-Policy": "no-referrer",
      "X-Content-Type-Options": "nosniff",
    },
  });
}
