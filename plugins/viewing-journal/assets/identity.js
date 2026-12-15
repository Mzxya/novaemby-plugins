const escapedInitials = { "&": "&amp;", "<": "&lt;", ">": "&gt;" };
const novaImages = new Map();
const failedImages = new Map();
const observedAvatars = new WeakSet();
const retryAfter = 60_000;

function avatarMarkup(name, id, service, version = "") {
  const initial = Array.from(String(name ?? "").trim())[0] || "·";
  const validId = id && id !== "0" && /^[a-z0-9_-]{1,160}$/i.test(id);
  const source = validId ? ` data-avatar-id="${id}" data-avatar-service="${service}"` : "";
  const revision = validId && /^\d{1,20}$/.test(version) ? ` data-avatar-version="${version}"` : "";
  return `<span class="user-avatar" aria-hidden="true"${source}${revision}><span>${escapedInitials[initial] ?? initial}</span></span>`;
}

export const userAvatar = (name, id) => avatarMarkup(name, id, "nova");
export const nextEmbyAvatar = (name, id, version) => avatarMarkup(name, id, "nextemby", version);

function novaAvatar(id) {
  const cached = novaImages.get(id);
  if (cached && cached.expires > Date.now()) return cached.request;
  const legacy = `/Users/${id}/Images/Primary?maxWidth=96`;
  const request = fetch(`/api/v1/admin/users/${id}`, {
    credentials: "same-origin", headers: { Accept: "application/json" }, signal: AbortSignal.timeout(4500),
  }).then(async response => {
    if (!response.ok) return response.status === 404 ? legacy : "";
    const user = await response.json();
    return user?.avatarTag ? `/api/v1/users/${id}/avatar?tag=${encodeURIComponent(user.avatarTag)}` : "";
  }).catch(() => "");
  if (novaImages.size >= 200) novaImages.delete(novaImages.keys().next().value);
  novaImages.set(id, { request, expires: Date.now() + retryAfter });
  return request;
}

async function loadAvatar(avatar) {
  const { avatarId, avatarService, avatarVersion } = avatar.dataset;
  const url = avatarService === "nova" ? await novaAvatar(avatarId)
    : new URL(`./agent-avatar/${avatarId}?t=${avatarVersion || "0"}`, import.meta.url).href;
  if (!avatar.isConnected || !url || (failedImages.get(url) ?? 0) > Date.now()) {
    observedAvatars.delete(avatar);
    return;
  }
  const image = new Image();
  image.alt = "";
  image.loading = "lazy";
  image.decoding = "async";
  image.addEventListener("load", () => {
    failedImages.delete(url);
    avatar.classList.add("has-image");
  }, { once: true });
  image.addEventListener("error", () => {
    if (failedImages.size >= 200) failedImages.delete(failedImages.keys().next().value);
    failedImages.set(url, Date.now() + retryAfter);
    observedAvatars.delete(avatar);
    image.remove();
  }, { once: true });
  image.src = url;
  avatar.append(image);
}

export function hydrateUserAvatars(root) {
  for (const avatar of root.querySelectorAll(".user-avatar[data-avatar-id]")) {
    if (observedAvatars.has(avatar)) continue;
    observedAvatars.add(avatar);
    loadAvatar(avatar);
  }
}
