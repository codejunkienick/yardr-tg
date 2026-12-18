// Synthetic operations for the same catalog used by the parcel scenes.
export function linesData(ru, ago, parcels) {
  const quota = [
    {
      provider: "Studio",
      label: ru ? "Неделя" : "Weekly",
      used_pct: 78,
      target_pct: 80,
      resets_at: ago(-240),
      burned_by: ["Audio"],
    },
    {
      provider: "Artwork",
      label: ru ? "День" : "Daily",
      used_pct: 100,
      exhausted: true,
      resets_at: ago(-45),
      burned_by: ["Covers"],
    },
    { provider: "Archive", label: ru ? "Месяц" : "Monthly" },
  ];
  const lines = [
    {
      depot: "Catalog",
      seats: { taken: 2, limit: 3, capped: true },
      badges: ["your_turn"],
      stages: [
        {
          stage: "Plan",
          group: "Imports",
          route_name: ru ? "Импорт музыкального каталога" : "Catalog imports",
          taken: 2,
          limit: 3,
          open: 1,
          badges: ["your_turn"],
          beads: [parcels[0]],
        },
        { stage: "Intake", human: true, open: 1, beads: [parcels[8]] },
      ],
      backlog: {
        count: 1,
        beads: [
          {
            id: "mx-301",
            state: "idle",
            title: ru ? "Выгрузить плейлист в CSV" : "Export a playlist as CSV",
          },
        ],
      },
      landings: [
        {
          bead: "mx-302",
          title: ru ? "Показать обложки альбомов" : "Show album artwork",
          landed_at: ago(15),
        },
        {
          bead: "mx-303",
          title: ru ? "Добавить год выпуска" : "Add release year",
          landed_at: ago(54),
        },
      ],
    },
    {
      depot: "Archives",
      seats: { taken: 1, limit: 1, capped: true },
      badges: ["waits", "held"],
      stages: [
        {
          stage: "Review",
          group: ru ? "Восстановление резервных копий медиатеки" : "Recovery",
          taken: 1,
          limit: 1,
          open: 1,
          badges: ["waits", "held"],
          beads: [parcels[1]],
        },
      ],
      backlog: { count: 0 },
    },
    {
      depot: "Library",
      seats: { taken: 0, limit: 0, capped: false },
      stages: [
        { stage: "Build", group: "Search", open: 1, beads: [parcels[2]] },
      ],
      backlog: { count: 0 },
    },
    {
      depot: "Studio",
      seats: { taken: 0, limit: 2, capped: true },
      stages: [
        {
          stage: "Build",
          group: "Audio",
          limit: 2,
          open: 1,
          beads: [parcels[3]],
        },
      ],
      backlog: { count: 0 },
    },
  ];
  const crew = {
    limited: false,
    members: [
      {
        name: "Mix",
        enabled: true,
        state: "running",
        status: "working",
        line_key: "take1",
        started_at: ago(84),
        model: "Stereo",
        model_source: "live",
        context_pct: 64,
        context_at: ago(2),
      },
      {
        name: ru ? "Синхронизация обложек" : "Artwork",
        enabled: true,
        state: "running",
        status: "blocked",
        nudge_stalled: true,
        line_key: "covers",
        started_at: ago(5),
        model: "Print",
        model_source: "configured",
      },
      {
        name: "Catalog",
        enabled: true,
        state: "running",
        status: "idle",
        login_screen: true,
        login_led: true,
        started_at: ago(3),
        context_pct: 0,
        context_at: ago(0),
      },
      { name: "Archive", enabled: true, state: "stopped" },
      { name: "Search", enabled: true, state: "failed" },
    ],
  };
  const timers = {
    limited: false,
    items: [
      {
        id: "mix",
        by: "Mix",
        to: "Catalog",
        to_user: false,
        due: ago(1),
        every: "30m",
        ends: ago(-240),
        unless: {
          bead: "mx-101",
          stage: "Build",
          drops_when: "reached_or_closed",
        },
        reason: ru
          ? "Сверить уровни громкости перед отправкой на мастеринг"
          : "Check levels before mastering",
      },
      {
        id: "sync",
        by: "Catalog",
        to: "Catalog",
        to_user: false,
        due: ago(-7),
        reason: ru ? "Сверить список треков" : "Check the track list",
      },
      {
        id: "art",
        by: "Mix",
        to: "Studio",
        to_user: true,
        due: ago(-56),
        reason_hidden: true,
      },
      {
        id: "release",
        by: "Mix",
        to: "Mix",
        to_user: false,
        due: ago(-1440),
        every: "24h",
        reason: ru ? "Проверить дату выхода" : "Check the release date",
      },
    ],
  };
  return {
    lines,
    quota,
    crew,
    timers,
    output: ru
      ? "Проверка уровня громкости\n\nТрек 1    −14 LUFS\nТрек 2    −13 LUFS\n\nГотово. Сверяем переходы между треками."
      : "Checking levels\n\nTrack 1    −14 LUFS\nTrack 2    −13 LUFS\n\nLevels matched. Checking transitions between tracks.",
  };
}
