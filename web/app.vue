<script setup lang="ts">
// Element Plus built-in texts (pagination, table empty state, …) follow the
// app locale via the config provider. Keyed by our i18n locale codes.
import de from 'element-plus/es/locale/lang/de'
import en from 'element-plus/es/locale/lang/en'
import eo from 'element-plus/es/locale/lang/eo'
import es from 'element-plus/es/locale/lang/es'
import fr from 'element-plus/es/locale/lang/fr'
import ja from 'element-plus/es/locale/lang/ja'
import ko from 'element-plus/es/locale/lang/ko'
import ru from 'element-plus/es/locale/lang/ru'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import zhHk from 'element-plus/es/locale/lang/zh-hk'
import zhTw from 'element-plus/es/locale/lang/zh-tw'

const { locale } = useI18n()

const elLocales: Record<string, typeof en> = {
  de,
  en,
  eo,
  es,
  fr,
  ja,
  ko,
  ru,
  zh: zhCn,
  'zh-HK': zhHk,
  'zh-TW': zhTw,
}
const elLocale = computed(() => elLocales[locale.value] ?? en)
</script>

<template>
  <el-config-provider :locale="elLocale">
    <div class="min-h-screen bg-gray-50 text-gray-800">
      <NuxtPage />
    </div>
  </el-config-provider>
</template>
