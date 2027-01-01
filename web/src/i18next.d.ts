import type commonEn from '../public/locales/en/common.json'
import type dashboardEn from '../public/locales/en/dashboard.json'
import type weatherEn from '../public/locales/en/weather.json'
import type chatEn from '../public/locales/en/chat.json'
import type familyChatEn from '../public/locales/en/familyChat.json'
import type infraEn from '../public/locales/en/infra.json'
import type kioskEn from '../public/locales/en/kiosk.json'
import type lactateEn from '../public/locales/en/lactate.json'
import type newsEn from '../public/locales/en/news.json'
import type notesEn from '../public/locales/en/notes.json'
import type tasksEn from '../public/locales/en/tasks.json'
import type settingsEn from '../public/locales/en/settings.json'
import type trainingEn from '../public/locales/en/training.json'
import type transitEn from '../public/locales/en/transit.json'
import type allowanceEn from '../public/locales/en/allowance.json'
import type workhoursEn from '../public/locales/en/workhours.json'
import type forgeEn from '../public/locales/en/forge.json'
import type forgeSettingsEn from '../public/locales/en/forgeSettings.json'
import type wordfeudEn from '../public/locales/en/wordfeud.json'
import type budgetEn from '../public/locales/en/budget.json'
import type salaryEn from '../public/locales/en/salary.json'
import type strideEn from '../public/locales/en/stride.json'
import type vaultEn from '../public/locales/en/vault.json'
import type skywatchEn from '../public/locales/en/skywatch.json'
import type groceryEn from '../public/locales/en/grocery.json'
import type wardrobeEn from '../public/locales/en/wardrobe.json'
import type offersEn from '../public/locales/en/offers.json'
import type racesEn from '../public/locales/en/races.json'
import type tripsEn from '../public/locales/en/trips.json'
import type verkstedEn from '../public/locales/en/verksted.json'
import type doomsdayEn from '../public/locales/en/doomsday.json'
import type multiplyEn from '../public/locales/en/multiply.json'
import type privacyEn from '../public/locales/en/privacy.json'
import type homeworkEn from '../public/locales/en/homework.json'
import type regnemesterEn from '../public/locales/en/regnemester.json'
import type suggestionsEn from '../public/locales/en/suggestions.json'
import type pokemonEn from '../public/locales/en/pokemon.json'
import type recipesEn from '../public/locales/en/recipes.json'
import type socksEn from '../public/locales/en/socks.json'
import type mediaEn from '../public/locales/en/media.json'
import type livestreamEn from '../public/locales/en/livestream.json'

declare module 'i18next' {
  interface CustomTypeOptions {
    defaultNS: 'common'
    resources: {
      common: typeof commonEn
      dashboard: typeof dashboardEn
      weather: typeof weatherEn
      chat: typeof chatEn
      familyChat: typeof familyChatEn
      infra: typeof infraEn
      kiosk: typeof kioskEn
      lactate: typeof lactateEn
      news: typeof newsEn
      notes: typeof notesEn
      tasks: typeof tasksEn
      settings: typeof settingsEn
      training: typeof trainingEn
      transit: typeof transitEn
      allowance: typeof allowanceEn
      workhours: typeof workhoursEn
      forge: typeof forgeEn
      forgeSettings: typeof forgeSettingsEn
      wordfeud: typeof wordfeudEn
      budget: typeof budgetEn
      salary: typeof salaryEn
      stride: typeof strideEn
      vault: typeof vaultEn
      skywatch: typeof skywatchEn
      grocery: typeof groceryEn
      wardrobe: typeof wardrobeEn
      offers: typeof offersEn
      races: typeof racesEn
      trips: typeof tripsEn
      verksted: typeof verkstedEn
      doomsday: typeof doomsdayEn
      multiply: typeof multiplyEn
      privacy: typeof privacyEn
      homework: typeof homeworkEn
      regnemester: typeof regnemesterEn
      suggestions: typeof suggestionsEn
      pokemon: typeof pokemonEn
      recipes: typeof recipesEn
      livestream: typeof livestreamEn
      media: typeof mediaEn
      socks: typeof socksEn
    }
  }
}
