export type JobStatus =
  | 'queued'
  | 'waiting_network'
  | 'active'
  | 'muxing'
  | 'paused'
  | 'needs_refresh'
  | 'completed'
  | 'failed'
  | 'canceled';

export type BudgetMode = 'primary_only' | 'tail_rescue' | 'full_aggregate';

export interface XRayCell {
  index: number;
  state: 'pending' | 'active' | 'done' | 'stolen';
  iface_id?: string;
  start_offset: number;
  end_offset: number;
}

export interface InterfaceProgress {
  id: string;
  name: string;
  kind: string;
  metered: boolean;
  status: string;
  active_workers: number;
  target_workers: number;
  speed_bps: number;
  downloaded_bytes: number;
  cap_bytes: number;
  steals: number;
}

export interface WorkerProgress {
  worker_id: number;
  interface_id: string;
  interface_name: string;
  downloaded_bytes: number;
  speed_bps: number;
  range_start: number;
  range_end: number;
  state: string;
  active_region_index: number;
}

export interface Job {
  id: string;
  url: string;
  filename: string;
  final_path: string;
  category: string;
  queue_id?: string;
  recipe_id?: string;
  description?: string;
  status: JobStatus;
  priority: number;
  total_size: number;
  downloaded_bytes: number;
  resumed_bytes: number;
  speed_bps: number;
  speed_limit_bps?: number;
  completion_action?: string;
  retry_count?: number;
  max_retries?: number;
  eta_seconds: number;
  total_steals: number;
  single_stream_fallback: boolean;
  resume_capability?: 'unknown' | 'advertised' | 'verified' | 'single_stream';
  attempt_route?: RoutingStatus;
  reliability_score: number;
  reliability_grade?: string;
  budget_mode: BudgetMode;
  metered_cap_bytes: number;
  max_conns_per_iface: number;
  scheduled_only: boolean;
  source_page_url?: string;
  has_auth_headers?: boolean;
  mux_progress?: number;
  media_kind?: string;
  convert_preset?: string;
  use_chrome_tls?: boolean;
  sha256?: string;
  error?: string;
  created_at: number;
  updated_at: number;
  completed_at?: number;
  next_retry_at?: number;
  interfaces?: InterfaceProgress[];
  workers?: WorkerProgress[];
  block_map?: XRayCell[];
}

export interface CategoryRule {
  id: string;
  name: string;
  builtin: boolean;
  extensions: string[];
  domains?: string[];
  save_dir?: string;
  remember_path?: boolean;
}

export interface DownloadQueue {
  id: string;
  name: string;
  builtin: boolean;
  enabled: boolean;
  window_enabled: boolean;
  days?: number[];
  start_hhmm: string;
  stop_hhmm: string;
  max_concurrent: number;
  max_retries: number;
  periodic_check_min: number;
  post_action: 'none' | 'exit_daemon' | 'sleep' | 'shutdown';
}

export interface TorrentFileInfo {
  index: number;
  path: string;
  length: number;
  bytes_completed: number;
  selected: boolean;
}

export interface TorrentProbeInfo {
  info_hash: string;
  name: string;
  source_type: string;
  total_bytes: number;
  files?: TorrentFileInfo[];
}

export interface TorrentSnapshot {
  id: string;
  info_hash: string;
  name: string;
  status: 'downloading' | 'seeding' | 'paused' | 'paused_killswitch' | 'completed' | 'error';
  save_dir: string;
  bound_iface_id: string;
  bound_iface_name: string;
  kill_switch_armed: boolean;
  kill_switch_tripped: boolean;
  kill_switch_reason?: string;
  total_bytes: number;
  downloaded_bytes: number;
  uploaded_bytes: number;
  download_bps: number;
  upload_bps: number;
  share_ratio: number;
  seed_ratio_limit: number;
  auto_stop_seeding: boolean;
  peers_connected: number;
  seeders: number;
  leechers: number;
  total_pieces: number;
  completed_pieces: number;
  files?: TorrentFileInfo[];
  error?: string;
  created_at: number;
  updated_at: number;
}

export interface PendingConfirmation {
  id: string;
  request: {
    save_dir?: string;
    url: string;
    filename?: string;
    source_page_url?: string;
    total_size?: number;
  };
  suggested_name: string;
  suggested_category: string;
  estimated_size: number;
  reliability_score?: number;
  reliability_grade?: string;
  created_at: number;
}

export interface NetInterface {
  guid: string;
  mac?: string;
  if_index: number;
  friendly_name: string;
  description: string;
  kind: string;
  likely_metered: boolean;
  local_ipv4?: string;
  gateways?: string[];
  dns_servers?: string[];
  receive_link_speed_bps: number;
  transmit_link_speed_bps: number;
}

export interface InterfacePref {
  enabled: boolean;
  cap_bytes: number;
  rate_limit_bps: number;
}

export interface InterfaceOverview {
  interface: NetInterface;
  stable_id: string;
  public_ip?: string;
  rtt_ms: number;
  counters: {
    rx_bytes: number;
    tx_bytes: number;
  };
  pref: InterfacePref;
  probe_error?: string;
}

export interface PoliteTelemetry {
  enabled: boolean;
  state: 'disabled' | 'monitoring' | 'throttling';
  baseline_rtt_ms: number;
  current_rtt_ms: number;
  target_rate_bps: number;
  gateway_target?: string;
  backoff_events: number;
  updated_at: string;
}

export interface Recipe {
  id: string;
  name: string;
  description: string;
  builtin: boolean;
  budget_mode: BudgetMode;
  tail_threshold_pct: number;
  metered_cap_bytes: number;
  metered_limit_bps: number;
  polite_mode: boolean;
  max_conns_per_iface: number;
  scheduled_only: boolean;
  schedule_start?: string;
  schedule_end?: string;
  auto_categorize: boolean;
}

export interface Settings {
  download_dir: string;
  max_concurrent_jobs: number;
  auto_categorize: boolean;
  confirm_browser_downloads?: boolean;
  show_transfer_popup?: boolean;
  show_complete_popup?: boolean;
  capture_file_types?: string[];
  excluded_sites?: string[];
  auto_check_updates?: boolean;
  global_limit_bps: number;
  max_conns_per_iface: number;
  polite: {
    enabled: boolean;
    spike_threshold_ms: number;
    min_rate_bps: number;
    max_rate_bps: number;
    backoff_factor: number;
  };
  budget: {
    mode: BudgetMode;
    tail_threshold_pct: number;
    metered_cap_bytes: number;
    allow_stall_rescue: boolean;
  };
  schedule: {
    enabled: boolean;
    start_hhmm: string;
    end_hhmm: string;
  };
  post_queue_action: 'none' | 'exit_daemon' | 'sleep' | 'shutdown';
  allow_power_actions: boolean;
  run_on_startup?: boolean;
  routing_mode?: RoutingMode;
  proxy_url?: string;
  proxy_username?: string;
  proxy_password?: string;
  has_proxy_password?: boolean;
  interface_prefs: Record<string, InterfacePref>;
}

export type RoutingMode = 'auto' | 'direct_multi_nic' | 'system_vpn' | 'custom_proxy';

export interface RoutingStatus {
  configured_mode: RoutingMode;
  effective_mode: RoutingMode;
  reason: string;
  vpn_adapter_name?: string;
  system_proxy_url?: string;
  active_nic_count: number;
  exit_ip?: string;
}

export interface RoutingTestResponse {
  ok: boolean;
  routing_mode: RoutingMode;
  effective_mode?: RoutingMode;
  reason?: string;
  vpn_adapter_name?: string;
  active_nic_count?: number;
  public_ip?: string;
  rtt_ms?: number;
  endpoint?: string;
  active_system_proxy?: string;
  error?: string;
}

export interface ReliabilityCheck {
  name: string;
  passed: boolean;
  points: number;
  max: number;
  detail: string;
}

export interface PreflightResponse {
  report: {
    score: number;
    grade: string;
    summary: string;
    checks: ReliabilityCheck[];
    filename: string;
    total_size: number;
    supports_range: boolean;
    etag?: string;
    last_modified?: string;
    resolved_url: string;
  };
  category: string;
  download_dir: string;
}

export interface DetectedMedia {
  id: string;
  url: string;
  filename?: string;
  mime_type?: string;
  content_length?: number;
  source_page_url?: string;
  tab_title?: string;
  detected_at: number;
}

export interface MediaFormat {
  format_id: string;
  ext: string;
  url: string;
  protocol?: string;
  width?: number;
  height?: number;
  fps?: number;
  vcodec?: string;
  acodec?: string;
  tbr_kbps?: number;
  filesize?: number;
  filesize_approx?: number;
  has_video: boolean;
  has_audio: boolean;
  label: string;
}

export interface SubtitleTrack {
  lang: string;
  ext: string;
  url: string;
  name?: string;
}

export interface PlaylistEntry {
  id: string;
  title: string;
  url: string;
  duration?: number;
}

export interface MediaInfo {
  id?: string;
  title: string;
  extractor: string;
  webpage_url: string;
  direct_kind: string;
  uploader?: string;
  duration?: number;
  thumbnail?: string;
  is_live?: boolean;
  has_drm?: boolean;
  formats: MediaFormat[];
  subtitles?: SubtitleTrack[];
  playlist_count?: number;
  entries?: PlaylistEntry[];
}

export interface ToolStatus {
  name: string;
  available: boolean;
  path?: string;
  source?: string;
  version?: string;
  error?: string;
}

export interface ToolsStatusReport {
  local_bin_dir: string;
  winget_hint: string;
  tools: ToolStatus[];
  ready: boolean;
}

export interface UpdateStatus {
  current_version: string;
  latest_version?: string;
  update_available: boolean;
  state: 'idle' | 'checking' | 'available' | 'up_to_date' | 'downloading' | 'verified' | 'installing' | 'error' | string;
  install_kind: 'installer' | 'portable' | string;
  asset_name?: string;
  asset_url?: string;
  asset_size?: number;
  checksum_url?: string;
  expected_sha256?: string;
  verified_sha256?: string;
  downloaded_path?: string;
  downloaded_bytes: number;
  total_bytes: number;
  progress_percent: number;
  release_notes?: string;
  release_url?: string;
  published_at?: string;
  last_checked_at?: string;
  error?: string;
}

export interface BrowserHostStatus {
  id: string;
  name: string;
  kind: 'chromium' | 'edge' | 'firefox' | string;
  registry_key: string;
  registered: boolean;
  manifest_path?: string;
  manifest_exists: boolean;
  points_to_host: boolean;
}

export interface NativeHostStatus {
  host_dir: string;
  wrapper_path: string;
  wrapper_exists: boolean;
  exe_path?: string;
  chromium_manifest: string;
  edge_manifest: string;
  firefox_manifest: string;
  registered_origins: {
    chromium_origins?: string[];
    edge_origins?: string[];
    firefox_ids?: string[];
  };
  browsers: BrowserHostStatus[];
}

export interface TelemetryFrame {
  type: string;
  timestamp: number;
  jobs: Job[];
  interfaces: InterfaceOverview[];
  routing_status?: RoutingStatus;
  polite: PoliteTelemetry;
  settings: Settings;
  total_speed_bps: number;
  interface_speeds: Record<string, number>;
  media?: DetectedMedia[];
  torrents?: TorrentSnapshot[];
  queues?: DownloadQueue[];
  categories?: CategoryRule[];
  pending_confirmations?: PendingConfirmation[];
  update?: UpdateStatus;
}
