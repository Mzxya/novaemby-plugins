const versionLabel = document.getElementById("pluginVersion");
const updateLink = document.getElementById("pluginUpdate");

async function checkForPluginUpdate() {
  try {
    const response = await fetch(new URL("./update-check", document.baseURI), {
      credentials: "same-origin",
      headers: { Accept: "application/json" },
      signal: AbortSignal.timeout(5000),
    });
    if (!response.ok) return;
    const result = await response.json();
    if (/^\d+\.\d+\.\d+$/.test(result.currentVersion)) {
      versionLabel.textContent = "v" + result.currentVersion;
    }
    if (result.checked !== true || result.updateAvailable !== true ||
        !/^\d+\.\d+\.\d+$/.test(result.latestVersion)) return;

    const release = new URL(result.releaseURL);
    if (release.protocol !== "https:" || release.hostname !== "github.com" ||
        !release.pathname.startsWith("/484198xx/novaemby-reelfootprint/releases/tag/")) return;
    updateLink.href = release.href;
    updateLink.textContent = matchMedia("(max-width: 580px)").matches
      ? "更新 v" + result.latestVersion : "有新版本 v" + result.latestVersion;
    updateLink.setAttribute("aria-label", "观影足迹当前版本 " + versionLabel.textContent +
      "，发现新版本 " + result.latestVersion + "，打开发布页");
    updateLink.title = "当前 " + versionLabel.textContent + "，最新 " + result.latestVersion;
    updateLink.hidden = false;
  } catch {
    // A failed version check should leave the installed version visible.
  }
}

checkForPluginUpdate();
