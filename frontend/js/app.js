const matchesElement = document.querySelector("#matches");
const coverageElement = document.querySelector("#coverage");
const dateInput = document.querySelector("#match-date");
const matchCount = document.querySelector("#match-count");
const providerBanner = document.querySelector("#provider-banner");
const systemState = document.querySelector("#system-state");

dateInput.value = localDate(new Date());
dateInput.addEventListener("change", loadMatches);

Promise.all([loadStatus(), loadMatches(), loadCoverage()]).catch(() => {
  systemState.textContent = "Data unavailable";
});

async function request(path) {
  const response = await fetch(path, { headers: { Accept: "application/json" } });
  const body = await response.json();
  if (!response.ok) throw new Error(body.error?.message || "Request failed");
  return body;
}

async function loadStatus() {
  try {
    const { data } = await request("/api/v1/status");
    providerBanner.textContent = data.message;
    providerBanner.classList.toggle("live", data.live_provider_configured);
    const healthy = data.providers.filter((provider) => provider.enabled && provider.health === "healthy").length;
    systemState.textContent = data.live_provider_configured ? `${healthy} provider${healthy === 1 ? "" : "s"} healthy` : "CSV mode";
  } catch (error) {
    providerBanner.textContent = error.message;
    providerBanner.classList.add("error");
  }
}

async function loadMatches() {
  matchesElement.innerHTML = '<div class="empty">Loading matches…</div>';
  try {
    const { data, meta } = await request(`/api/v1/matches?date=${encodeURIComponent(dateInput.value)}`);
    matchCount.textContent = `${meta.count} match${meta.count === 1 ? "" : "es"}`;
    if (!data.length) {
      matchesElement.innerHTML = '<div class="empty">No matches are stored for this date. Configure a provider or import CSV data.</div>';
      return;
    }
    const groups = new Map();
    data.forEach((match) => {
      const key = `${match.country}|${match.league}`;
      groups.set(key, [...(groups.get(key) || []), match]);
    });
    matchesElement.replaceChildren(...Array.from(groups.entries(), ([key, matches]) => leagueCard(key, matches)));
  } catch (error) {
    matchesElement.innerHTML = `<div class="empty error">${escapeHTML(error.message)}</div>`;
  }
}

async function loadCoverage() {
  coverageElement.innerHTML = '<div class="empty">Loading coverage…</div>';
  try {
    const { data } = await request("/api/v1/coverage");
    if (!data.length) {
      coverageElement.innerHTML = '<div class="empty">No league coverage recorded yet.</div>';
      return;
    }
    coverageElement.replaceChildren(...data.map(coverageCard));
  } catch (error) {
    coverageElement.innerHTML = `<div class="empty error">${escapeHTML(error.message)}</div>`;
  }
}

function leagueCard(key, matches) {
  const [country, league] = key.split("|");
  const article = element("article", "league-card");
  const heading = element("div", "league-title");
  heading.innerHTML = `<h3>${escapeHTML(league)}</h3><p>${escapeHTML(country || "International")}</p>`;
  article.append(heading, ...matches.map(matchRow));
  return article;
}

function matchRow(match) {
  const row = element("div", "match-row");
  const kickoff = match.kickoff_precision === "date"
    ? "Time unavailable"
    : new Intl.DateTimeFormat([], { hour: "2-digit", minute: "2-digit" }).format(new Date(match.kickoff_at));
  const score = match.home_score == null ? match.status.replaceAll("_", " ") : `${match.home_score} – ${match.away_score}`;
  row.innerHTML = `
    <span class="kickoff">${escapeHTML(kickoff)}</span>
    <span class="teams"><span>${escapeHTML(match.home_team)}</span><span>${escapeHTML(match.away_team)}</span></span>
    <span class="score">${escapeHTML(score)}</span>`;
  return row;
}

function coverageCard(item) {
  const card = element("article", "coverage-card");
  const capabilities = [];
  Object.entries(item.coverage || {}).forEach(([provider, fields]) => {
    Object.entries(fields).filter(([, available]) => available).forEach(([field]) => capabilities.push(`${provider}: ${field.replaceAll("_", " ")}`));
  });
  card.innerHTML = `
    <h3>${escapeHTML(item.league)}</h3>
    <p>${escapeHTML(item.country || "International")} · ${item.match_count} stored matches${item.current_season ? ` · season ${escapeHTML(item.current_season)}` : ""}</p>
    <div class="coverage-tags">${capabilities.map((capability) => `<span>${escapeHTML(capability)}</span>`).join("") || "<span>Coverage unknown</span>"}</div>`;
  return card;
}

function element(tag, className) {
  const node = document.createElement(tag);
  node.className = className;
  return node;
}

function localDate(date) {
  const offset = date.getTimezoneOffset() * 60000;
  return new Date(date.getTime() - offset).toISOString().slice(0, 10);
}

function escapeHTML(value) {
  return String(value).replace(/[&<>'"]/g, (character) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", "'": "&#39;", '"': "&quot;",
  })[character]);
}
