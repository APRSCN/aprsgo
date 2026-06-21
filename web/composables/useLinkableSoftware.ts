type LinkableDirectory = Record<string, string>

const LINKABLE_DIRECTORY_URL = 'https://linkable.aprs.cn/linkable.json'
const LINKABLE_STORAGE_KEY = 'aprsgo.linkableDirectory'
const FALLBACK_SERVER_SOFTWARE = ['aprsgo', 'aprsc', 'aprsd', 'javaprssrvr']

let refreshStarted = false

function normalizeSoftwareName(software: string): string {
  if (!software) return ''
  return software.trim().split(/\s+/)[0].toLowerCase()
}

function normalizeDirectory(value: unknown): LinkableDirectory {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return {}

  const directory: LinkableDirectory = {}
  for (const [key, url] of Object.entries(value)) {
    if (typeof url !== 'string') continue

    const name = normalizeSoftwareName(key)
    if (!name) continue

    directory[name] = url
  }

  return directory
}

function hasDirectory(directory: LinkableDirectory): boolean {
  return Object.keys(directory).length > 0
}

function readStoredDirectory(): LinkableDirectory {
  try {
    const raw = localStorage.getItem(LINKABLE_STORAGE_KEY)
    if (!raw) return {}
    return normalizeDirectory(JSON.parse(raw))
  } catch {
    return {}
  }
}

function writeStoredDirectory(directory: LinkableDirectory) {
  try {
    localStorage.setItem(LINKABLE_STORAGE_KEY, JSON.stringify(directory))
  } catch {
    /* localStorage can be unavailable or full; the in-memory directory still works. */
  }
}

export function useLinkableSoftware() {
  const directory = useState<LinkableDirectory>('linkable-software-directory', () => ({}))

  function isServerSoftware(software: string): boolean {
    const name = normalizeSoftwareName(software)
    if (!name) return false

    const currentDirectory = directory.value
    if (hasDirectory(currentDirectory)) {
      return Object.prototype.hasOwnProperty.call(currentDirectory, name)
    }

    return FALLBACK_SERVER_SOFTWARE.includes(name)
  }

  async function refreshDirectory() {
    if (refreshStarted) return
    refreshStarted = true

    try {
      const res = await fetch(LINKABLE_DIRECTORY_URL, { cache: 'no-store' })
      if (!res.ok) return

      const nextDirectory = normalizeDirectory(await res.json())
      if (!hasDirectory(nextDirectory)) return

      directory.value = nextDirectory
      writeStoredDirectory(nextDirectory)
    } catch {
      /* Keep using localStorage or the built-in fallback. */
    }
  }

  onMounted(() => {
    const storedDirectory = readStoredDirectory()
    if (hasDirectory(storedDirectory)) {
      directory.value = storedDirectory
    }

    refreshDirectory()
  })

  return {
    isServerSoftware,
  }
}
