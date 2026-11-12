const matchesElement = document.querySelector("#matches");
const strongestElement = document.querySelector("#strongest");
const performanceElement = document.querySelector("#performance-cards");
const coverageElement = document.querySelector("#coverage");
const dateInput = document.querySelector("#match-date");
const matchCount = document.querySelector("#match-count");
const providerBanner = document.querySelector("#provider-banner");
const systemState = document.querySelector("#system-state");
const searchInput = document.querySelector("#match-search");
const confidenceFilter = document.querySelector("#confidence-filter");
const forecastOnly = document.querySelector("#forecast-only");
const previousDate = document.querySelector("#previous-date");
const todayDate = document.querySelector("#today-date");
const nextDate = document.querySelector("#next-date");
const installButton = document.querySelector("#install-app");

let dailyMatches = [];
let dailyForecasts = [];
let dailyMeta = { count: 0 };
let installPrompt;

const requestedDate = new URLSearchParams(window.location.search).get("date");
dateInput.value = /^\d{4}-\d{2}-\d{2}$/.test(requestedDate || "")
  ? requestedDate
  : localDate(new Date());
dateInput.addEventListener("change", () => {
  setDeskDate(dateInput.value);
});
previousDate.addEventListener("click", () => moveDate(-1));
todayDate.addEventListener("click", () => setDeskDate(localDate(new Date())));
nextDate.addEventListener("click", () => moveDate(1));
searchInput.addEventListener("input", renderDailyMatches);
confidenceFilter.addEventListener("change", renderDailyMatches);
forecastOnly.addEventListener("change", renderDailyMatches);
window.addEventListener("beforeinstallprompt", (event) => {
  event.preventDefault();
  installPrompt = event;
  installButton.hidden = false;
});
window.addEventListener("appinstalled", () => {
  installPrompt = undefined;
  installButton.hidden = true;
});
installButton.addEventListener("click", async () => {
  if (!installPrompt) return;
  installPrompt.prompt();
  await installPrompt.userChoice;
  installPrompt = undefined;
  installButton.hidden = true;
});

if ("serviceWorker" in navigator) {
  window.addEventListener("load", () => navigator.serviceWorker.register("/service-worker.js"));
}

Promise.all([loadStatus(), loadDailyDesk(), loadPerformance(), loadCoverage()]).catch(() => {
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
    systemState.textContent = data.live_provider_configured
      ? `${healthy} provider${healthy === 1 ? "" : "s"} healthy`
      : "CSV mode";
  } catch (error) {
    providerBanner.textContent = error.message;
    providerBanner.classList.add("error");
  }
}

async function loadDailyDesk() {
  matchesElement.innerHTML = loading("Loading matches and forecasts…");
  strongestElement.innerHTML = loading("Ranking available forecasts…");
  const date = encodeURIComponent(dateInput.value);
  try {
    const [matchesResponse, forecastsResponse, strongestResponse] = await Promise.all([
      request(`/api/v1/matches?date=${date}`),
      request(`/api/v1/forecasts?date=${date}`),
      request(`/api/v1/forecasts/strongest?date=${date}`),
    ]);
    dailyMatches = matchesResponse.data;
    dailyForecasts = forecastsResponse.data;
    dailyMeta = matchesResponse.meta;
    renderDailyMatches();
    renderStrongest(strongestResponse.data);
  } catch (error) {
    const message = `<div class="empty error">${escapeHTML(error.message)}</div>`;
    matchesElement.innerHTML = message;
    strongestElement.innerHTML = message;
  }
}

function renderDailyMatches() {
  const forecastsByMatch = new Map(dailyForecasts.map((forecast) => [forecast.match_id, forecast]));
  const query = searchInput.value.trim().toLocaleLowerCase();
  const confidence = confidenceFilter.value;
  const matches = dailyMatches.filter((match) => {
    const forecast = forecastsByMatch.get(match.id);
    const searchable = `${match.home_team} ${match.away_team} ${match.league} ${match.country}`.toLocaleLowerCase();
    return (!query || searchable.includes(query))
      && (confidence === "all" || forecast?.confidence === confidence)
      && (!forecastOnly.checked || Boolean(forecast));
  });
  matchCount.textContent = matches.length === dailyMeta.count
    ? `${dailyMeta.count} match${dailyMeta.count === 1 ? "" : "es"}`
    : `${matches.length} of ${dailyMeta.count}`;
  if (!dailyMatches.length) {
    matchesElement.innerHTML = '<div class="empty">No matches are stored for this date. Configure a provider or import licensed CSV data.</div>';
    return;
  }
  if (!matches.length) {
    matchesElement.innerHTML = '<div class="empty">No matches meet the current filters.</div>';
    return;
  }
  const groups = new Map();
  matches.forEach((match) => {
    const key = `${match.country}|${match.league}`;
    groups.set(key, [...(groups.get(key) || []), match]);
  });
  matchesElement.replaceChildren(
    ...Array.from(groups.entries(), ([key, groupedMatches]) => (
      leagueCard(key, groupedMatches, forecastsByMatch)
    )),
  );
}

function renderStrongest(forecasts) {
  if (!forecasts.length) {
    strongestElement.innerHTML = '<div class="empty">No eligible pre-kickoff forecasts are available for this date.</div>';
    return;
  }
  strongestElement.replaceChildren(...forecasts.map(strongestCard));
}

async function loadPerformance() {
  performanceElement.innerHTML = loading("Loading performance evidence…");
  try {
    const { data, meta } = await request("/api/v1/performance");
    const cards = [];
    const validation = meta.current_model?.parameters?.historical_validation;
    if (validation) cards.push(validationCard(meta.current_model, validation));
    cards.push(...data.map(performanceCard));
    performanceElement.replaceChildren(...cards);
    if (!cards.length) {
      performanceElement.innerHTML = '<div class="empty">No validated or completed forecast sample is available yet.</div>';
    }
  } catch (error) {
    performanceElement.innerHTML = `<div class="empty error">${escapeHTML(error.message)}</div>`;
  }
}

async function loadCoverage() {
  coverageElement.innerHTML = loading("Loading coverage…");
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

function leagueCard(key, matches, forecastsByMatch) {
  const [country, league] = key.split("|");
  const article = element("article", "league-card");
  const heading = element("div", "league-title");
  heading.innerHTML = `<h3>${escapeHTML(league)}</h3><p>${escapeHTML(country || "International")}</p>`;
  article.append(heading, ...matches.map((match) => matchRow(match, forecastsByMatch.get(match.id))));
  return article;
}

function matchRow(match, forecast) {
  const row = element("article", "match-row");
  const kickoff = match.kickoff_precision === "date"
    ? "Time unavailable"
    : new Intl.DateTimeFormat([], { hour: "2-digit", minute: "2-digit" }).format(new Date(match.kickoff_at));
  const score = match.home_score == null
    ? match.status.replaceAll("_", " ")
    : `${match.home_score} – ${match.away_score}`;
  row.innerHTML = `
    <div class="match-core">
      <span class="kickoff">${escapeHTML(kickoff)}</span>
      <span class="teams"><span>${escapeHTML(match.home_team)}</span><span>${escapeHTML(match.away_team)}</span></span>
      <span class="score">${escapeHTML(score)}</span>
    </div>
    ${forecastSummary(forecast)}`;
  return row;
}

function forecastSummary(forecast) {
  if (!forecast) return '<div class="forecast-unavailable">Forecast not generated</div>';
  if (!forecast.probabilities) {
    return `<div class="forecast-unavailable"><strong>Insufficient data</strong><span>${escapeHTML(forecast.analysis.headline)}</span></div>`;
  }
  return `
    <div class="forecast-summary">
      <div class="forecast-meta">
        <span class="forecast-label">Model forecast</span>
        <span class="confidence ${escapeHTML(forecast.confidence)}">${escapeHTML(capitalize(forecast.confidence))} confidence</span>
        <span>${escapeHTML(forecast.data_quality)} data</span>
      </div>
      ${probabilityStrip(forecast.probabilities)}
      <p>${escapeHTML(forecast.analysis.headline)}</p>
      <p class="analyst-note">${escapeHTML(forecast.analysis.goal_outlook)}</p>
      <small>Model ${escapeHTML(forecast.model_version)} · generated before kickoff</small>
      ${forecastDetails(forecast)}
    </div>`;
}

function strongestCard(forecast) {
  const card = element("article", "forecast-card");
  card.innerHTML = `
    <div class="forecast-card-head">
      <div><p>${escapeHTML(forecast.league)}</p><h3>${escapeHTML(forecast.home_team)} <span>vs</span> ${escapeHTML(forecast.away_team)}</h3></div>
      <span class="rank-score" title="Comparative ranking score, not a probability">${forecast.strength_score.toFixed(1)}</span>
    </div>
    ${probabilityStrip(forecast.probabilities)}
    <p>${escapeHTML(forecast.analysis.headline)}</p>
    <p class="analyst-note">${escapeHTML(forecast.analysis.goal_outlook)}</p>
    <div class="forecast-meta">
      <span class="confidence ${escapeHTML(forecast.confidence)}">${escapeHTML(capitalize(forecast.confidence))}</span>
      <span>${escapeHTML(forecast.data_quality)} data</span>
    </div>
    ${forecastDetails(forecast)}`;
  return card;
}

function forecastDetails(forecast) {
  const expectedGoals = forecast.expected_goals || {};
  const overUnder = forecast.over_under?.["2.5"] || {};
  const btts = forecast.btts || {};
  const scorelines = forecast.most_likely_scorelines || [];
  const notes = forecast.analysis?.notes || [];
  return `
    <details class="analysis-detail">
      <summary>Open full analysis</summary>
      <div class="analysis-grid">
        ${analysisMetric("Expected goals", `${decimal(expectedGoals.home)} – ${decimal(expectedGoals.away)}`, "Home – Away")}
        ${analysisMetric("Over 2.5", percent(overUnder.over), `Under ${percent(overUnder.under)}`)}
        ${analysisMetric("Both score", percent(btts.yes), `No ${percent(btts.no)}`)}
        ${analysisMetric("Model strength", forecast.strength_score?.toFixed(1) || "—", "Comparative score")}
      </div>
      <div class="evidence-block">
        <h4>Most likely scorelines</h4>
        <div class="scoreline-list">
          ${scorelines.slice(0, 5).map((item) => `
            <span><strong>${item.home_goals}–${item.away_goals}</strong>${percent(item.probability)}</span>
          `).join("") || "<span>Unavailable</span>"}
        </div>
      </div>
      <div class="evidence-block">
        <h4>Evidence notes</h4>
        <ul>${notes.map((note) => `<li>${escapeHTML(note)}</li>`).join("")}</ul>
      </div>
      <dl class="traceability">
        <div><dt>Prediction</dt><dd>#${forecast.prediction_id}</dd></div>
        <div><dt>Model</dt><dd>${escapeHTML(forecast.model_version)}</dd></div>
        <div><dt>Generated</dt><dd>${formatTimestamp(forecast.generated_at)}</dd></div>
        <div><dt>Input cutoff</dt><dd>${formatTimestamp(forecast.input_cutoff)}</dd></div>
      </dl>
      <p class="detail-disclaimer">${escapeHTML(forecast.disclaimer)}</p>
    </details>`;
}

function analysisMetric(label, value, note) {
  return `<div><span>${escapeHTML(label)}</span><strong>${escapeHTML(value)}</strong><small>${escapeHTML(note)}</small></div>`;
}

function probabilityStrip(probabilities) {
  return `
    <div class="probability-strip" aria-label="Home draw away probabilities">
      ${probabilityCell("Home", probabilities.home)}
      ${probabilityCell("Draw", probabilities.draw)}
      ${probabilityCell("Away", probabilities.away)}
    </div>`;
}

function probabilityCell(label, value) {
  const percentage = Math.round(value * 100);
  return `<div><span>${label}</span><strong>${percentage}%</strong><i style="--probability:${percentage}%"></i></div>`;
}

function validationCard(model, validation) {
  const card = element("article", "performance-card featured");
  card.innerHTML = `
    <p class="eyebrow">Historical holdout</p>
    <h3>Model ${escapeHTML(model.version)} validation</h3>
    <div class="metric-row">
      ${metric("Matches", validation.evaluated_matches)}
      ${metric("Log loss", validation.log_loss.toFixed(3))}
      ${metric("Brier", validation.brier_score.toFixed(3))}
    </div>
    <p>Chronological, leakage-safe evaluation. Lower log loss and Brier scores are better.</p>`;
  return card;
}

function performanceCard(item) {
  const card = element("article", "performance-card");
  if (item.status !== "measured") {
    card.innerHTML = `<h3>${escapeHTML(item.model_name)} ${escapeHTML(item.model_version)}</h3><p>Insufficient completed pre-kickoff forecasts for live measurement.</p>`;
    return card;
  }
  card.innerHTML = `
    <p class="eyebrow">Live immutable forecasts</p>
    <h3>${escapeHTML(item.model_name)} ${escapeHTML(item.model_version)}</h3>
    <div class="metric-row">
      ${metric("Forecasts", item.evaluated_predictions)}
      ${metric("Accuracy", formatPercent(item.accuracy))}
      ${metric("Log loss", item.log_loss.toFixed(3))}
      ${metric("Brier", item.brier_score.toFixed(3))}
    </div>
    <p>Only the latest stored forecast before kickoff is counted for each match and model version.</p>
    ${calibrationChart(item.calibration_bins)}`;
  return card;
}

function calibrationChart(bins) {
  if (!bins?.length) return "";
  return `
    <details class="calibration-detail">
      <summary>View calibration</summary>
      <div class="calibration-chart">
        ${bins.map((bin) => `
          <div>
            <span>${escapeHTML(bin.range)} · n=${bin.count}</span>
            <div aria-label="Forecast ${percent(bin.average_probability)}, observed ${percent(bin.observed_accuracy)}">
              <i style="--forecast:${Math.round(bin.average_probability * 100)}%"></i>
              <b style="--observed:${Math.round(bin.observed_accuracy * 100)}%"></b>
            </div>
          </div>`).join("")}
      </div>
      <p class="chart-key"><span>Forecast probability</span><span>Observed accuracy</span></p>
    </details>`;
}

function metric(label, value) {
  return `<div><span>${escapeHTML(label)}</span><strong>${escapeHTML(value)}</strong></div>`;
}

function coverageCard(item) {
  const card = element("article", "coverage-card");
  const capabilities = [];
  Object.entries(item.coverage || {}).forEach(([provider, fields]) => {
    Object.entries(fields).filter(([, available]) => available).forEach(([field]) => {
      capabilities.push(`${provider}: ${field.replaceAll("_", " ")}`);
    });
  });
  card.innerHTML = `
    <h3>${escapeHTML(item.league)}</h3>
    <p>${escapeHTML(item.country || "International")} · ${item.match_count} stored matches${item.current_season ? ` · season ${escapeHTML(item.current_season)}` : ""}</p>
    <div class="coverage-tags">${capabilities.map((capability) => `<span>${escapeHTML(capability)}</span>`).join("") || "<span>Coverage unknown</span>"}</div>`;
  return card;
}

function loading(message) {
  return `<div class="empty">${escapeHTML(message)}</div>`;
}

function formatPercent(value) {
  return `${Math.round(value * 100)}%`;
}

function percent(value) {
  return Number.isFinite(value) ? formatPercent(value) : "—";
}

function decimal(value) {
  return Number.isFinite(value) ? value.toFixed(2) : "—";
}

function capitalize(value) {
  return value.charAt(0).toUpperCase() + value.slice(1);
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

function moveDate(days) {
  const date = new Date(`${dateInput.value}T12:00:00`);
  date.setDate(date.getDate() + days);
  setDeskDate(localDate(date));
}

function setDeskDate(value) {
  dateInput.value = value;
  const url = new URL(window.location.href);
  url.searchParams.set("date", value);
  window.history.replaceState({}, "", url);
  loadDailyDesk();
}

function formatTimestamp(value) {
  if (!value) return "Unavailable";
  return new Intl.DateTimeFormat([], {
    dateStyle: "medium", timeStyle: "short",
  }).format(new Date(value));
}

function escapeHTML(value) {
  return String(value).replace(/[&<>'"]/g, (character) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", "'": "&#39;", '"': "&quot;",
  })[character]);
}
