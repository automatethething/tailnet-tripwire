const POSTHOG_HOST = "https://logs.petrichorlabs.ca";
const POSTHOG_HOSTNAME = "logs.petrichorlabs.ca";

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const match = url.pathname.match(/^\/(?:ingest|inject)(\/.*)?$/);
    if (!match) {
      return env.ASSETS.fetch(request);
    }

    const targetPath = match[1] || "/";
    const targetUrl = new URL(targetPath + url.search, POSTHOG_HOST);

    const headers = new Headers();
    for (const [k, v] of request.headers.entries()) {
      const lower = k.toLowerCase();
      if (
        lower === "host" ||
        lower.startsWith("cf-") ||
        lower === "x-forwarded-host" ||
        lower === "x-forwarded-proto" ||
        lower === "x-real-ip" ||
        lower === "cookie"
      ) {
        continue;
      }
      headers.set(k, v);
    }
    headers.set("host", POSTHOG_HOSTNAME);

    const init = {
      method: request.method,
      headers,
      redirect: "manual",
    };
    if (request.method !== "GET" && request.method !== "HEAD") {
      init.body = request.body;
    }

    const upstream = await fetch(targetUrl.toString(), init);
    const respHeaders = new Headers(upstream.headers);
    respHeaders.delete("set-cookie");

    return new Response(upstream.body, {
      status: upstream.status,
      statusText: upstream.statusText,
      headers: respHeaders,
    });
  },
};
