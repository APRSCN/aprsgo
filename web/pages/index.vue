<script setup lang="ts">
import type { Status, Stats, Series, ClientList } from '~/types/api'

const api = useApi()
const { t, locale, locales, setLocale } = useI18n()
const { isServerSoftware } = useLinkableSoftware()

type LocaleOption = {
  code: string
  name?: string
}

const status = ref<Status | null>(null)
const stats = ref<Stats | null>(null)
const clientList = ref<ClientList | null>(null)
const error = ref<string>('')
const clientsError = ref<string>('')
const loading = ref(true)
let statusTimer: ReturnType<typeof setInterval> | null = null
let statsTimer: ReturnType<typeof setInterval> | null = null

// Client-list pagination and sorting (server-side). The default order —
// uptime ascending, i.e. longest-connected first — is stable across
// refreshes: rows keep their position and new connections append at the end.
const clientPage = ref(1)
const clientPageSize = ref(20)
const clientSort = ref('uptime')
const clientOrder = ref<'asc' | 'desc'>('asc')
let clientReqSeq = 0

async function refreshStatus() {
  try {
    status.value = await api.getStatus()
    error.value = ''
  } catch (e: any) {
    error.value = e?.message || 'failed to load status'
  } finally {
    loading.value = false
  }
}

async function refreshClients() {
  const seq = ++clientReqSeq
  try {
    const res = await api.getClients({
      page: String(clientPage.value),
      page_size: String(clientPageSize.value),
      sort: clientSort.value,
      order: clientOrder.value,
    })
    if (seq !== clientReqSeq) return // superseded by a newer request
    clientList.value = res
    // The server clamps out-of-range pages (e.g. after clients disconnect);
    // follow it so the pager stays in sync.
    if (res.page !== clientPage.value) clientPage.value = res.page
    clientsError.value = ''
  } catch (e: any) {
    if (seq !== clientReqSeq) return
    clientsError.value = e?.message || 'failed to load clients'
  }
}

async function refreshStats() {
  try {
    stats.value = await api.getStats({ since: '24h' })
  } catch {
    /* charts are best-effort */
  }
}

onMounted(() => {
  refreshStatus()
  refreshClients()
  refreshStats()
  statusTimer = setInterval(() => {
    refreshStatus()
    refreshClients()
  }, 3000)
  statsTimer = setInterval(refreshStats, 60000)
})

onUnmounted(() => {
  if (statusTimer) clearInterval(statusTimer)
  if (statsTimer) clearInterval(statsTimer)
})

// Refetch as soon as the pager or sort changes (the 3s timer keeps the
// current page fresh in between).
watch([clientPage, clientPageSize, clientSort, clientOrder], () => {
  refreshClients()
})

function onClientSortChange({ prop, order }: { prop: string; order: 'ascending' | 'descending' | null }) {
  if (!order) {
    // Sort cleared: back to the stable default order.
    clientSort.value = 'uptime'
    clientOrder.value = 'asc'
  } else {
    clientSort.value = prop
    clientOrder.value = order === 'descending' ? 'desc' : 'asc'
  }
  clientPage.value = 1
}

const server = computed(() => status.value?.server)
const uplinks = computed(() => status.value?.uplinks ?? [])
const anyUplinkUp = computed(() => uplinks.value.some(link => link.up))
const peers = computed(() => status.value?.peers ?? [])
const listeners = computed(() => status.value?.listeners ?? [])
const clients = computed(() => clientList.value?.clients ?? [])
const clientTotal = computed(() => clientList.value?.total ?? 0)
const totals = computed(() => status.value?.totals)
const displayError = computed(() => error.value || clientsError.value)
const totalClients = computed(() =>
  listeners.value.reduce((s, l) => s + (l.online_client || 0), 0),
)

const memoryRows = computed(() => {
  const m = server.value?.memory
  if (!m) return []
  return [
    { k: t('memory.systemTotal'), v: formatMB(m.total) },
    { k: t('memory.systemUsed'), v: formatMB(m.used) },
    { k: t('memory.process'), v: formatMB(m.self) },
    { k: t('memory.heap'), v: formatMB(m.heap) },
    { k: t('memory.currentAlloc'), v: formatMB(m.current_allocated) },
    { k: t('memory.totalAlloc'), v: formatMB(m.total_allocated) },
    { k: t('memory.nextGC'), v: formatMB(m.next_gc) },
    { k: t('memory.gcCount'), v: formatNumber(m.num_gc) },
    { k: t('memory.mallocs'), v: formatNumber(m.malloc) },
    { k: t('memory.frees'), v: formatNumber(m.free) },
    { k: t('memory.gcPause'), v: `${(m.pause_total_sec || 0).toFixed(4)} s` },
  ]
})

type GraphKey = 'memory' | 'uplink_packet_rx' | 'uplink_packet_tx' | 'uplink_bytes_rx' | 'uplink_bytes_tx'
const graphKey = ref<GraphKey>('uplink_packet_rx')
const graphOptions = computed(() => [
  { value: 'uplink_packet_rx' as GraphKey, label: t('stats.uplinkPacketRX') },
  { value: 'uplink_packet_tx' as GraphKey, label: t('stats.uplinkPacketTX') },
  { value: 'uplink_bytes_rx' as GraphKey, label: t('stats.uplinkBytesRX') },
  { value: 'uplink_bytes_tx' as GraphKey, label: t('stats.uplinkBytesTX') },
  { value: 'memory' as GraphKey, label: t('stats.memory') },
])
const graphData = computed<Series>(() => (stats.value ? stats.value[graphKey.value] : []) as Series)
const graphFormatter = computed(() => {
  if (graphKey.value.includes('bytes')) return (v: number) => formatBytes(v)
  if (graphKey.value === 'memory') return (v: number) => formatMB(v)
  return (v: number) => formatNumber(v)
})
const graphTitle = computed(() => graphOptions.value.find((o) => o.value === graphKey.value)?.label ?? '')
const localeOptions = computed(() => unref(locales) as LocaleOption[])
const currentLocaleName = computed(
  () => localeOptions.value.find((l) => l.code === locale.value)?.name ?? locale.value,
)

function onLocaleChange(code: string) {
  if (code === locale.value) return
  setLocale(code as any)
}
</script>

<template>
  <div class="mx-auto max-w-[1600px] px-4 py-6">
    <!-- Header -->
    <header class="mb-6 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
      <div class="flex items-center gap-3">
        <img src="/logo.svg" alt="logo" class="h-10 w-10" @error="(e: any) => (e.target.style.display = 'none')" />
        <div>
          <h1 class="text-2xl font-semibold">{{ t('app.title') }}</h1>
          <p class="text-sm text-gray-500">{{ server?.software }} {{ server?.codename }}</p>
        </div>
      </div>
      <div class="flex flex-wrap items-center justify-start gap-2 sm:justify-end">
        <el-dropdown trigger="click" placement="bottom-end" @command="onLocaleChange">
          <el-button
            size="small"
            class="language-trigger"
            :aria-label="t('lang.label')"
            :title="`${t('lang.label')}: ${currentLocaleName}`"
          >
            <svg
              class="language-trigger__icon"
              aria-hidden="true"
              viewBox="0 0 512 512"
              xmlns="http://www.w3.org/2000/svg"
            >
              <path
                d="M478.33 433.6l-90-218a22 22 0 0 0-40.67 0l-90 218a22 22 0 1 0 40.67 16.79L316.66 406h102.67l18.33 44.39A22 22 0 0 0 458 464a22 22 0 0 0 20.32-30.4ZM334.83 362 368 281.65 401.17 362Z"
              />
              <path
                d="M267.84 342.92a22 22 0 0 0-4.89-30.7c-.2-.15-15-11.13-36.49-34.73 39.65-53.68 62.11-114.75 71.27-143.49H330a22 22 0 0 0 0-44H214V70a22 22 0 0 0-44 0v20H54a22 22 0 0 0 0 44h197.25c-9.52 26.95-27.05 69.5-53.79 108.36-31.41-41.68-43.08-68.65-43.17-68.87a22 22 0 0 0-40.58 17c.58 1.38 14.55 34.23 52.86 83.93.92 1.19 1.83 2.35 2.74 3.51-39.24 44.35-77.74 71.86-93.85 80.74a22 22 0 1 0 21.07 38.63c2.16-1.18 48.6-26.89 101.63-85.59 22.52 24.08 38 35.44 38.93 36.1a22 22 0 0 0 30.75-4.9Z"
              />
            </svg>
            <el-icon class="language-trigger__arrow" aria-hidden="true"><ElIconArrowDown /></el-icon>
          </el-button>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item
                v-for="l in localeOptions"
                :key="l.code"
                :command="l.code"
                class="language-option"
                :class="{ 'language-option--active': l.code === locale }"
              >
                <span>{{ l.name ?? l.code }}</span>
                <el-icon v-if="l.code === locale" class="language-option__check" aria-hidden="true">
                  <ElIconCheck />
                </el-icon>
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
        <el-tag v-if="anyUplinkUp" type="success" effect="dark">{{ t('header.uplinkOnline') }}</el-tag>
        <el-tag v-else type="info" effect="dark">{{ t('header.noUplink') }}</el-tag>
        <el-tag v-if="peers.length" type="warning" effect="dark">{{ t('header.peers', { n: peers.length }) }}</el-tag>
      </div>
    </header>

    <el-alert v-if="displayError" :title="displayError" type="error" show-icon class="mb-4" />

    <div v-loading="loading">
      <!-- Summary cards -->
      <section v-if="server" class="mb-6 grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard :label="t('card.serverId')" :value="server.id" />
        <StatCard :label="t('card.uptime')" :value="formatUptime(server.uptime)" />
        <StatCard :label="t('card.onlineClients')" :value="String(totalClients)" />
        <StatCard :label="t('card.cpu')" :value="`${server.percent.toFixed(1)} %`" />
      </section>

      <!-- Totals cards -->
      <section v-if="totals" class="mb-6 grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-6">
        <StatCard :label="t('totals.packetsRx')" :value="formatNumber(totals.packet_rx)" />
        <StatCard :label="t('totals.packetsTx')" :value="formatNumber(totals.packet_tx)" />
        <StatCard :label="t('totals.bytesRx')" :value="formatBytes(totals.bytes_rx)" />
        <StatCard :label="t('totals.bytesTx')" :value="formatBytes(totals.bytes_tx)" />
        <StatCard :label="t('totals.dupes')" :value="formatNumber(totals.dupes)" />
        <StatCard :label="t('totals.positionCache')" :value="formatNumber(totals.position_cache)" />
      </section>

      <!-- Server + Memory -->
      <div class="mb-6 grid grid-cols-1 gap-6 lg:grid-cols-2">
        <el-card v-if="server" shadow="never">
          <template #header><span class="font-medium">{{ t('server.title') }}</span></template>
          <el-descriptions :column="1" border size="small">
            <el-descriptions-item :label="t('server.version')">{{ server.software }} {{ server.version }} {{ server.codename }}</el-descriptions-item>
            <el-descriptions-item :label="t('server.admin')">{{ server.admin }}</el-descriptions-item>
            <el-descriptions-item v-if="server.email?.trim()" :label="t('server.email')">{{ server.email }}</el-descriptions-item>
            <el-descriptions-item :label="t('server.osArch')">{{ server.os }} / {{ server.arch }}</el-descriptions-item>
            <el-descriptions-item :label="t('server.cpuModel')">{{ server.model }}</el-descriptions-item>
            <el-descriptions-item :label="t('server.time')">{{ formatTime(server.now) }}</el-descriptions-item>
          </el-descriptions>
        </el-card>

        <el-card v-if="server" shadow="never">
          <template #header><span class="font-medium">{{ t('memory.title') }}</span></template>
          <el-descriptions :column="2" border size="small">
            <el-descriptions-item v-for="row in memoryRows" :key="row.k" :label="row.k">{{ row.v }}</el-descriptions-item>
          </el-descriptions>
        </el-card>
      </div>

      <el-alert v-if="status?.data_plane?.overflows" class="mb-4" type="warning" :closable="false"
        :title="t('links.busLoss', { dropped: status.data_plane.dropped, abandoned: status.data_plane.abandoned })" />

      <!-- Uplink -->
      <el-card class="mb-6" shadow="never">
        <template #header>
          <span class="font-medium">{{ t('uplink.title') }}</span>
          <span class="ml-2 text-xs text-gray-400">{{ t('uplink.subtitle') }}</span>
        </template>
        <div v-for="uplink in uplinks" :key="uplink.group" class="mb-4">
          <div class="mb-2 font-medium">{{ uplink.group }} · {{ t(`links.state.${uplink.state}`) }}</div>
          <el-descriptions :column="3" border size="small">
            <el-descriptions-item :label="t('uplink.serverId')">{{ uplink.server_id || '-' }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.software')">{{ uplink.server || '-' }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.configuredHost')">{{ uplink.host }}:{{ uplink.port }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.realAddr')">
              <a v-if="uplink.real_addr" :href="serverStatusLink(uplink.real_addr)" target="_blank" class="text-blue-600 hover:underline">{{ uplink.real_addr }}</a>
              <span v-else>-</span>
            </el-descriptions-item>
            <el-descriptions-item :label="t('uplink.protocolMode')">{{ uplink.protocol }} / {{ uplink.mode }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.connectedSince')">{{ formatTime(uplink.uptime) }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.lastRx')">{{ timeAgo(uplink.last) }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.packetsRxTx')">{{ formatNumber(uplink.packet_rx) }} / {{ formatNumber(uplink.packet_tx) }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.rxDupErr')">{{ formatNumber(uplink.packet_rx_dup) }} / {{ formatNumber(uplink.packet_rx_err) }}</el-descriptions-item>
            <el-descriptions-item :label="t('uplink.bytesRate')">{{ formatRate(uplink.bytes_rx_rate) }} / {{ formatRate(uplink.bytes_tx_rate) }}</el-descriptions-item>
            <el-descriptions-item :label="t('links.queue')">{{ uplink.queue.pending }} / {{ uplink.queue.capacity }}</el-descriptions-item>
            <el-descriptions-item :label="t('links.loss')">{{ formatNumber(uplink.queue.dropped + uplink.queue.abandoned + uplink.output.dropped_packets) }}</el-descriptions-item>
            <el-descriptions-item :label="t('links.lastError')">{{ uplink.last_error || '-' }}</el-descriptions-item>
          </el-descriptions>
        </div>
        <el-empty v-if="!uplinks.length" :description="t('uplink.none')" :image-size="60" />
      </el-card>

      <!-- Core peers -->
      <el-card v-if="peers.length" class="mb-6" shadow="never">
        <template #header>
          <span class="font-medium">{{ t('peers.title') }}</span>
          <span class="ml-2 text-xs text-gray-400">{{ t('peers.subtitle') }}</span>
        </template>
        <el-table :data="peers" size="small" stripe>
          <el-table-column prop="name" :label="t('peers.name')" min-width="160" />
          <el-table-column prop="id" :label="t('peers.serverId')" min-width="120" />
          <el-table-column prop="group" :label="t('links.group')" min-width="100" />
          <el-table-column :label="t('links.status')" min-width="160">
            <template #default="{ row }">{{ row.protocol }} · {{ t(`links.state.${row.state}`) }}</template>
          </el-table-column>
          <el-table-column :label="t('links.lastRxTx')" min-width="160">
            <template #default="{ row }">{{ timeAgo(row.last_rx) }} / {{ timeAgo(row.last_tx) }}</template>
          </el-table-column>
          <el-table-column :label="t('uplink.packetsRxTx')" min-width="140">
            <template #default="{ row }">{{ formatNumber(row.statistics.received_packets) }} / {{ formatNumber(row.statistics.sent_packets) }}</template>
          </el-table-column>
          <el-table-column :label="t('links.loss')" min-width="100">
            <template #default="{ row }">{{ formatNumber(row.queue.dropped + row.queue.abandoned + row.statistics.dropped_packets) }}</template>
          </el-table-column>
          <el-table-column prop="last_error" :label="t('links.lastError')" min-width="180" />
          <el-table-column :label="t('peers.address')" min-width="200">
            <template #default="{ row }">
              <a :href="serverStatusLink(row.addr)" target="_blank" class="text-blue-600 hover:underline">{{ row.addr }}</a>
            </template>
          </el-table-column>
        </el-table>
      </el-card>

      <!-- Stats charts -->
      <el-card class="mb-6" shadow="never">
        <template #header>
          <div class="flex items-center justify-between">
            <span class="font-medium">{{ t('stats.title') }}</span>
            <el-select v-model="graphKey" size="small" style="width: 220px">
              <el-option v-for="o in graphOptions" :key="o.value" :label="o.label" :value="o.value" />
            </el-select>
          </div>
        </template>
        <StatsChart :title="graphTitle" :data="graphData" :value-formatter="graphFormatter" />
      </el-card>

      <!-- Listeners -->
      <el-card class="mb-6" shadow="never">
        <template #header><span class="font-medium">{{ t('listeners.title') }}</span></template>
        <el-table :data="listeners" size="small" stripe>
          <el-table-column prop="name" :label="t('listeners.name')" min-width="150" />
          <el-table-column prop="mode" :label="t('listeners.mode')" width="90" />
          <el-table-column prop="protocol" :label="t('listeners.proto')" width="70" />
          <el-table-column :label="t('listeners.address')" min-width="160">
            <template #default="{ row }">{{ row.host }}:{{ row.port }}</template>
          </el-table-column>
          <el-table-column prop="filter" :label="t('listeners.filter')" min-width="120" />
          <el-table-column :label="t('listeners.clients')" width="100">
            <template #default="{ row }">{{ row.online_client }} / {{ row.peak_client }}</template>
          </el-table-column>
          <el-table-column :label="t('listeners.pktsTxRx')" width="140">
            <template #default="{ row }">{{ formatNumber(row.packet_tx) }} / {{ formatNumber(row.packet_rx) }}</template>
          </el-table-column>
          <el-table-column :label="t('listeners.bytesTxRx')" width="150">
            <template #default="{ row }">{{ formatBytes(row.bytes_tx) }} / {{ formatBytes(row.bytes_rx) }}</template>
          </el-table-column>
          <el-table-column :label="t('listeners.txRxRate')" width="150">
            <template #default="{ row }">{{ formatRate(row.bytes_tx_rate) }} / {{ formatRate(row.bytes_rx_rate) }}</template>
          </el-table-column>
        </el-table>
      </el-card>

      <!-- Clients (paginated server-side; sorted stably so rows don't jump) -->
      <el-card shadow="never">
        <template #header><span class="font-medium">{{ t('clients.title', { n: clientTotal }) }}</span></template>
        <el-table
          :data="clients"
          size="small"
          stripe
          max-height="600"
          :default-sort="{ prop: 'uptime', order: 'ascending' }"
          @sort-change="onClientSortChange"
        >
          <el-table-column :label="t('clients.port')" width="80" prop="port" sortable="custom" />
          <el-table-column :label="t('clients.username')" min-width="120" prop="id" sortable="custom">
            <template #default="{ row }">
              <a v-if="isServerSoftware(row.software)" :href="serverStatusLink(row.addr)" target="_blank" class="text-blue-600 hover:underline">{{ row.id }}</a>
              <a v-else :href="callsignLink(row.id)" target="_blank" class="text-gray-700 hover:underline">{{ row.id }}</a>
            </template>
          </el-table-column>
          <el-table-column prop="addr" :label="t('clients.address')" min-width="160" sortable="custom" />
          <el-table-column :label="t('clients.verified')" width="100" prop="verified" sortable="custom">
            <template #default="{ row }">
              <el-tag :type="row.verified ? 'success' : 'info'" size="small">{{ row.verified ? t('clients.yes') : t('clients.no') }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('clients.up')" width="110" prop="uptime" sortable="custom">
            <template #default="{ row }">{{ timeAgo(row.uptime) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.lastIn')" width="110" prop="last" sortable="custom">
            <template #default="{ row }">{{ timeAgo(row.last) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.lastOut')" width="110" prop="last_tx" sortable="custom">
            <template #default="{ row }">{{ timeAgo(row.last_tx) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.software')" min-width="150" prop="software" sortable="custom">
            <template #default="{ row }">
              <span :class="{ 'font-medium text-blue-700': isServerSoftware(row.software) }">{{ row.software }} {{ row.version }}</span>
            </template>
          </el-table-column>
          <el-table-column :label="t('clients.pktsTx')" width="100" prop="packet_tx" sortable="custom">
            <template #default="{ row }">{{ formatNumber(row.packet_tx) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.pktsRxDupErr')" width="160" prop="packet_rx" sortable="custom">
            <template #default="{ row }">{{ formatNumber(row.packet_rx) }} / {{ formatNumber(row.packet_rx_dup) }} / {{ formatNumber(row.packet_rx_err) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.bytesTx')" width="110" prop="bytes_tx" sortable="custom">
            <template #default="{ row }">{{ formatBytes(row.bytes_tx) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.bytesRx')" width="110" prop="bytes_rx" sortable="custom">
            <template #default="{ row }">{{ formatBytes(row.bytes_rx) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.txRxRate')" width="150">
            <template #default="{ row }">{{ formatRate(row.bytes_tx_rate) }} / {{ formatRate(row.bytes_rx_rate) }}</template>
          </el-table-column>
          <el-table-column :label="t('clients.outQ')" width="90" prop="out_q" sortable="custom" />
          <el-table-column :label="t('clients.msgRcpts')" width="100" prop="msg_rcpts" sortable="custom" />
          <el-table-column prop="filter" :label="t('clients.filter')" min-width="140" sortable="custom" />
        </el-table>
        <div class="mt-3 flex justify-end">
          <el-pagination
            v-model:current-page="clientPage"
            v-model:page-size="clientPageSize"
            :total="clientTotal"
            :page-sizes="[20, 50, 100, 200]"
            layout="total, sizes, prev, pager, next, jumper"
            size="small"
            background
          />
        </div>
      </el-card>
    </div>

    <footer class="mt-8 text-center text-xs text-gray-400">{{ t('footer.text') }}</footer>
  </div>
</template>

<style scoped>
.language-trigger {
  align-items: center;
  border-radius: 9999px !important;
  gap: 2px;
  padding: 0 10px !important;
}

.language-trigger__icon {
  color: #374151;
  fill: currentColor;
  height: 17px;
  width: 17px;
}

.language-trigger__arrow {
  color: #6b7280;
  font-size: 12px;
  margin-left: 2px;
}

.language-option {
  align-items: center;
  display: flex;
  gap: 12px;
  justify-content: space-between;
  min-width: 168px;
}

.language-option--active {
  color: var(--el-color-primary);
  font-weight: 600;
}

.language-option__check {
  flex: 0 0 auto;
}
</style>
