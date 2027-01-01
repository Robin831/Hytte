import { Routes, Route, Navigate, useParams } from 'react-router'
import Sidebar from './components/Sidebar'
import ProtectedRoute from './components/ProtectedRoute'
import FeatureRoute from './components/FeatureRoute'
import KioskPage from './pages/KioskPage'
import HomePage from './pages/HomePage'
import Login from './pages/Login'
import PrivacyPage from './pages/PrivacyPage'
import Settings from './pages/Settings'
import Weather from './pages/Weather'
import CalendarPage from './pages/CalendarPage'
import Webhooks from './pages/Webhooks'
import News from './pages/News'
import Notes from './pages/Notes'
import Tasks from './pages/Tasks'
import Links from './pages/Links'
import LactateTests from './pages/LactateTests'
import LactateNewTest from './pages/LactateNewTest'
import LactateTestDetail from './pages/LactateTestDetail'
import LactateInsights from './pages/LactateInsights'
import Chat from './pages/Chat'
import FamilyChat from './pages/FamilyChat'
import Training from './pages/Training'
import TrainingDetail from './pages/TrainingDetail'
import TrainingCompare from './pages/TrainingCompare'
import TrainingTrends from './pages/TrainingTrends'
import StridePage from './pages/StridePage'
import Infra from './pages/Infra'
import Admin from './pages/Admin'
import Suggestions from './pages/Suggestions'
import Family from './pages/Family'
import FamilyChildDetail from './pages/FamilyChildDetail'
import FamilyRewards from './pages/FamilyRewards'
import FamilyChallenges from './pages/family/FamilyChallenges'
import Stars from './pages/Stars'
import StarBadges from './pages/StarBadges'
import StarChallenges from './pages/StarChallenges'
import StarLeaderboard from './pages/StarLeaderboard'
import StarRewards from './pages/StarRewards'
import Transit from './pages/Transit'
import WorkHoursPage from './pages/WorkHoursPage'
import AllowancePage from './pages/AllowancePage'
import MyChoresPage from './pages/MyChoresPage'
import ForgeDashboardPage from './pages/ForgeDashboardPage'
import ForgeSettingsPage from './pages/ForgeSettingsPage'
import MezzaninePage from './pages/MezzaninePage'
import ForgeCostsDashboardPage from './pages/ForgeCostsDashboardPage'
import EventsPage from './pages/EventsPage'
import IngotsPage from './pages/IngotsPage'
import AnvilsPage from './pages/AnvilsPage'
import WorkerDetailPage from './pages/WorkerDetailPage'
import WordfeudPage from './pages/WordfeudPage'
import BudgetPage from './pages/BudgetPage'
import BudgetImport from './pages/BudgetImport'
import BudgetCharts from './pages/BudgetCharts'
import BudgetLoan from './pages/BudgetLoan'
import BudgetRecurring from './pages/BudgetRecurring'
import BudgetCategories from './pages/BudgetCategories'
import BudgetAccounts from './pages/BudgetAccounts'
import SalaryPage from './pages/SalaryPage'
import BudgetCreditCards from './pages/BudgetCreditCards'
import BudgetRegning from './pages/BudgetRegning'
import BudgetVariables from './pages/BudgetVariables'
import Vault from './pages/Vault'
import SkyWatchPage from './pages/SkyWatchPage'
import GroceryPage from './pages/GroceryPage'
import RecipesPage from './pages/RecipesPage'
import LivePage from './pages/LivePage'
import LiveBroadcast from './pages/LiveBroadcast'
import LiveWatch from './pages/LiveWatch'
import LiveReplay from './pages/LiveReplay'
import PublicWatch from './pages/PublicWatch'
import RecipeDetail from './pages/RecipeDetail'
import RecipeCookMode from './pages/RecipeCookMode'
import MealPlanner from './pages/MealPlanner'
import WardrobePage from './pages/WardrobePage'
import OffersPage from './pages/OffersPage'
import RacesPage from './pages/races/RacesPage'
import RaceDetailPage from './pages/races/RaceDetailPage'
import TripsPage from './pages/trips/TripsPage'
import TripPage from './pages/trips/TripPage'
import Verksted from './pages/Verksted'
import SocksPage from './pages/socks/SocksPage'
import MediaPage from './pages/media/MediaPage'
import Doomsday from './pages/Doomsday'
import Multiply from './pages/Multiply'
import HomeworkPage from './pages/HomeworkPage'
import HomeworkChat from './pages/HomeworkChat'
import HomeworkSettings from './pages/HomeworkSettings'
import HomeworkParentReview from './pages/HomeworkParentReview'
import MathLanding from './pages/Math'
import MathMarathon from './pages/MathMarathon'
import MathBlitz from './pages/MathBlitz'
import MathPractice from './pages/MathPractice'
import MathLeaderboard from './pages/MathLeaderboard'
import MathHeatmap from './pages/MathHeatmap'
import MathAchievements from './pages/MathAchievements'
import PokemonSets from './pages/PokemonSets'
import PokemonSet from './pages/PokemonSet'
import PokemonTop from './pages/PokemonTop'
import PokemonSingles from './pages/PokemonSingles'
import PokemonScanned from './pages/PokemonScanned'
import { AchievementUnlockOverlay } from './components/regnemester/AchievementUnlockOverlay'
import ChatSignIn from './pages/familychat/ChatSignIn'
import { useIsChatApp } from './pages/familychat/chatApp'
import { useSyncLanguagePreference } from './hooks/useSyncLanguagePreference'

function OldChatLink() {
  const { conversationId } = useParams()
  return <Navigate to={`/family-chat/${conversationId}`} replace />
}

function MainLayout() {
  useSyncLanguagePreference()
  const chatApp = useIsChatApp()
  return (
    <div className="flex min-h-screen bg-gray-900 text-white">
      {!chatApp && <Sidebar />}

      <main className={`flex-1 min-w-0 ${chatApp ? '' : 'pt-14 md:pt-0'}`}>
        <Routes>
          {/* Public routes */}
          <Route path="/" element={<HomePage />} />
          {/* The old dashboard and today pages now live at "/". */}
          <Route path="/today" element={<Navigate to="/" replace />} />
          <Route path="/dashboard" element={<Navigate to="/" replace />} />
          <Route path="/login" element={<Login />} />
          <Route path="/privacy" element={<PrivacyPage />} />
          <Route path="/weather" element={<Weather />} />

          {/* Feature-gated routes */}
          <Route
            path="/calendar"
            element={
              <FeatureRoute feature="calendar">
                <CalendarPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/webhooks"
            element={
              <FeatureRoute feature="webhooks">
                <Webhooks />
              </FeatureRoute>
            }
          />
          <Route
            path="/news"
            element={
              <FeatureRoute feature="news">
                <News />
              </FeatureRoute>
            }
          />
          <Route
            path="/notes"
            element={
              <FeatureRoute feature="notes">
                <Notes />
              </FeatureRoute>
            }
          />
          <Route
            path="/tasks"
            element={
              <FeatureRoute feature="tasks">
                <Tasks />
              </FeatureRoute>
            }
          />
          <Route
            path="/vault"
            element={
              <FeatureRoute feature="vault">
                <Vault />
              </FeatureRoute>
            }
          />
          <Route
            path="/chat"
            element={
              <FeatureRoute feature="chat">
                <Chat />
              </FeatureRoute>
            }
          />
          <Route
            path="/family-chat/:conversationId?"
            element={
              <ChatSignIn>
                <FeatureRoute feature="family_chat">
                  <FamilyChat />
                </FeatureRoute>
              </ChatSignIn>
            }
          />
          {/* Notifications sent before 2027 link here. */}
          <Route path="/familychat/:conversationId" element={<OldChatLink />} />

          {/* Lactate routes */}
          <Route
            path="/lactate"
            element={
              <FeatureRoute feature="lactate">
                <LactateTests />
              </FeatureRoute>
            }
          />
          <Route
            path="/lactate/new"
            element={
              <FeatureRoute feature="lactate">
                <LactateNewTest />
              </FeatureRoute>
            }
          />
          <Route
            path="/lactate/insights"
            element={
              <FeatureRoute feature="lactate">
                <LactateInsights />
              </FeatureRoute>
            }
          />
          <Route
            path="/lactate/:id"
            element={
              <FeatureRoute feature="lactate">
                <LactateTestDetail />
              </FeatureRoute>
            }
          />

          {/* Training routes */}
          <Route
            path="/training"
            element={
              <FeatureRoute feature="training">
                <Training />
              </FeatureRoute>
            }
          />
          <Route
            path="/training/compare"
            element={
              <FeatureRoute feature="training">
                <TrainingCompare />
              </FeatureRoute>
            }
          />
          <Route
            path="/training/trends"
            element={
              <FeatureRoute feature="training">
                <TrainingTrends />
              </FeatureRoute>
            }
          />
          <Route
            path="/training/stride"
            element={
              <FeatureRoute feature="stride">
                <StridePage />
              </FeatureRoute>
            }
          />
          <Route
            path="/training/:id"
            element={
              <FeatureRoute feature="training">
                <TrainingDetail />
              </FeatureRoute>
            }
          />

          {/* Infra route */}
          <Route
            path="/infra"
            element={
              <FeatureRoute feature="infra">
                <Infra />
              </FeatureRoute>
            }
          />

          {/* Kids Stars routes */}
          <Route
            path="/family"
            element={
              <FeatureRoute feature="kids_stars">
                <Family />
              </FeatureRoute>
            }
          />
          <Route
            path="/family/children/:id"
            element={
              <FeatureRoute feature="kids_stars" familyRole="parent">
                <FamilyChildDetail />
              </FeatureRoute>
            }
          />
          <Route
            path="/family/rewards"
            element={
              <FeatureRoute feature="kids_stars" familyRole="parent">
                <FamilyRewards />
              </FeatureRoute>
            }
          />
          <Route
            path="/family/challenges"
            element={
              <FeatureRoute feature="kids_stars" familyRole="parent">
                <FamilyChallenges />
              </FeatureRoute>
            }
          />
          <Route
            path="/stars"
            element={
              <FeatureRoute feature="kids_stars" familyRole="child">
                <Stars />
              </FeatureRoute>
            }
          />
          <Route
            path="/stars/badges"
            element={
              <FeatureRoute feature="kids_stars" familyRole="child">
                <StarBadges />
              </FeatureRoute>
            }
          />
          <Route
            path="/stars/challenges"
            element={
              <FeatureRoute feature="kids_stars" familyRole="child">
                <StarChallenges />
              </FeatureRoute>
            }
          />
          <Route
            path="/stars/leaderboard"
            element={
              <FeatureRoute feature="kids_stars" familyRole="child">
                <StarLeaderboard />
              </FeatureRoute>
            }
          />
          <Route
            path="/stars/rewards"
            element={
              <FeatureRoute feature="kids_stars" familyRole="child">
                <StarRewards />
              </FeatureRoute>
            }
          />
          <Route
            path="/links"
            element={
              <FeatureRoute feature="links">
                <Links />
              </FeatureRoute>
            }
          />

          {/* Transit route */}
          <Route
            path="/transit"
            element={
              <FeatureRoute feature="transit">
                <Transit />
              </FeatureRoute>
            }
          />

          {/* Work Hours route */}
          <Route
            path="/workhours"
            element={
              <FeatureRoute feature="work_hours">
                <WorkHoursPage />
              </FeatureRoute>
            }
          />

          {/* Kids Allowance routes */}
          <Route
            path="/allowance"
            element={
              <FeatureRoute feature="kids_allowance" familyRole="parent">
                <AllowancePage />
              </FeatureRoute>
            }
          />
          <Route
            path="/chores"
            element={
              <FeatureRoute feature="kids_allowance" familyRole="child">
                <MyChoresPage />
              </FeatureRoute>
            }
          />

          {/* Wordfeud route */}
          <Route
            path="/wordfeud"
            element={
              <FeatureRoute feature="wordfeud">
                <WordfeudPage />
              </FeatureRoute>
            }
          />

          {/* Budget routes */}
          <Route
            path="/budget"
            element={
              <FeatureRoute feature="budget">
                <BudgetPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/import"
            element={
              <FeatureRoute feature="budget">
                <BudgetImport />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/charts"
            element={
              <FeatureRoute feature="budget">
                <BudgetCharts />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/loans"
            element={
              <FeatureRoute feature="budget">
                <BudgetLoan />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/recurring"
            element={
              <FeatureRoute feature="budget">
                <BudgetRecurring />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/categories"
            element={
              <FeatureRoute feature="budget">
                <BudgetCategories />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/accounts"
            element={
              <FeatureRoute feature="budget">
                <BudgetAccounts />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/credit-cards"
            element={
              <FeatureRoute feature="budget">
                <BudgetCreditCards />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/regning"
            element={
              <FeatureRoute feature="budget">
                <BudgetRegning />
              </FeatureRoute>
            }
          />
          <Route
            path="/budget/variables"
            element={
              <FeatureRoute feature="budget">
                <BudgetVariables />
              </FeatureRoute>
            }
          />

          {/* Sky Watch route */}
          <Route
            path="/skywatch"
            element={
              <FeatureRoute feature="skywatch">
                <SkyWatchPage />
              </FeatureRoute>
            }
          />

          {/* Grocery list route */}
          <Route
            path="/grocery"
            element={
              <FeatureRoute feature="grocery">
                <GroceryPage />
              </FeatureRoute>
            }
          />

          {/* Livestream (Hytte-krwxy) */}
          <Route
            path="/live"
            element={
              <FeatureRoute feature="livestream">
                <LivePage />
              </FeatureRoute>
            }
          />
          <Route
            path="/live/broadcast"
            element={
              <FeatureRoute feature="livestream">
                <LiveBroadcast />
              </FeatureRoute>
            }
          />
          <Route
            path="/live/replay/:id"
            element={
              <FeatureRoute feature="livestream">
                <LiveReplay />
              </FeatureRoute>
            }
          />
          <Route
            path="/live/:id"
            element={
              <FeatureRoute feature="livestream">
                <LiveWatch />
              </FeatureRoute>
            }
          />

          {/* Recipe routes */}
          <Route
            path="/recipes"
            element={
              <FeatureRoute feature="recipes">
                <RecipesPage />
              </FeatureRoute>
            }
          />
          {/* Registered before /recipes/:id for readability; React Router ranks
              the static segment above the dynamic one either way. */}
          <Route
            path="/recipes/planner"
            element={
              <FeatureRoute feature="recipes">
                <MealPlanner />
              </FeatureRoute>
            }
          />
          <Route
            path="/recipes/:id"
            element={
              <FeatureRoute feature="recipes">
                <RecipeDetail />
              </FeatureRoute>
            }
          />
          <Route
            path="/recipes/:id/cook"
            element={
              <FeatureRoute feature="recipes">
                <RecipeCookMode />
              </FeatureRoute>
            }
          />

          {/* Kids' wardrobe route */}
          <Route
            path="/wardrobe"
            element={
              <FeatureRoute feature="wardrobe">
                <WardrobePage />
              </FeatureRoute>
            }
          />

          {/* Grocery offers route */}
          <Route
            path="/offers"
            element={
              <FeatureRoute feature="offers">
                <OffersPage />
              </FeatureRoute>
            }
          />

          {/* Race catalog routes */}
          <Route
            path="/races"
            element={
              <FeatureRoute feature="races">
                <RacesPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/races/:id"
            element={
              <FeatureRoute feature="races">
                <RaceDetailPage />
              </FeatureRoute>
            }
          />

          <Route
            path="/socks"
            element={
              <FeatureRoute requireAdmin>
                <SocksPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/media"
            element={
              <FeatureRoute requireAdmin>
                <MediaPage />
              </FeatureRoute>
            }
          />

          {/* Trip routes */}
          <Route
            path="/verksted"
            element={
              <FeatureRoute feature="verksted">
                <Verksted />
              </FeatureRoute>
            }
          />
          <Route
            path="/trips"
            element={
              <FeatureRoute feature="trips">
                <TripsPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/trips/:id"
            element={
              <FeatureRoute feature="trips">
                <TripPage />
              </FeatureRoute>
            }
          />

          {/* Homework routes */}
          <Route
            path="/homework"
            element={
              <FeatureRoute feature="homework" familyRole="child">
                <HomeworkPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/homework/settings"
            element={
              <FeatureRoute feature="homework" familyRole="child">
                <HomeworkSettings />
              </FeatureRoute>
            }
          />
          <Route
            path="/homework/review"
            element={
              <FeatureRoute feature="homework" familyRole="parent">
                <HomeworkParentReview />
              </FeatureRoute>
            }
          />
          <Route
            path="/homework/:id"
            element={
              <FeatureRoute feature="homework" familyRole="child">
                <HomeworkChat />
              </FeatureRoute>
            }
          />

          {/* Salary estimator route */}
          <Route
            path="/salary"
            element={
              <FeatureRoute feature="salary">
                <SalaryPage />
              </FeatureRoute>
            }
          />

          {/* Regnemester math game routes */}
          <Route
            path="/math"
            element={
              <FeatureRoute feature="regnemester">
                <MathLanding />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/play/marathon"
            element={
              <FeatureRoute feature="regnemester">
                <MathMarathon />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/play/blitz"
            element={
              <FeatureRoute feature="regnemester">
                <MathBlitz />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/play/practice"
            element={
              <FeatureRoute feature="regnemester">
                <MathPractice />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/leaderboard"
            element={
              <FeatureRoute feature="regnemester">
                <MathLeaderboard />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/heatmap"
            element={
              <FeatureRoute feature="regnemester">
                <MathHeatmap />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/achievements"
            element={
              <FeatureRoute feature="regnemester">
                <MathAchievements />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/dommedag"
            element={
              <FeatureRoute feature="dommedag">
                <Doomsday />
              </FeatureRoute>
            }
          />
          <Route
            path="/math/gangesprint"
            element={
              <FeatureRoute feature="gangesprint">
                <Multiply />
              </FeatureRoute>
            }
          />

          {/* Pokémon collection routes */}
          <Route
            path="/pokemon"
            element={
              <FeatureRoute feature="pokemon">
                <PokemonSets />
              </FeatureRoute>
            }
          />
          <Route
            path="/pokemon/top"
            element={
              <FeatureRoute feature="pokemon">
                <PokemonTop />
              </FeatureRoute>
            }
          />
          <Route
            path="/pokemon/singles"
            element={
              <FeatureRoute feature="pokemon">
                <PokemonSingles />
              </FeatureRoute>
            }
          />
          <Route
            path="/pokemon/scanned"
            element={
              <FeatureRoute feature="pokemon">
                <PokemonScanned />
              </FeatureRoute>
            }
          />
          <Route
            path="/pokemon/sets/:id"
            element={
              <FeatureRoute feature="pokemon">
                <PokemonSet />
              </FeatureRoute>
            }
          />

          {/* Protected routes (accessible to all authenticated users) */}
          {/* Note: FeatureRoute also supports requireAdmin prop for admin-only routes */}
          <Route
            path="/settings"
            element={
              <ProtectedRoute>
                <Settings />
              </ProtectedRoute>
            }
          />

          {/* Forge dashboard — admin only */}
          <Route
            path="/forge"
            element={
              <FeatureRoute requireAdmin>
                <ForgeDashboardPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/settings"
            element={
              <FeatureRoute requireAdmin>
                <ForgeSettingsPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/mezzanine"
            element={
              <FeatureRoute requireAdmin>
                <MezzaninePage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/mezzanine/worker/:id"
            element={
              <FeatureRoute requireAdmin>
                <WorkerDetailPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/mezzanine/events"
            element={
              <FeatureRoute requireAdmin>
                <EventsPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/mezzanine/costs"
            element={
              <FeatureRoute requireAdmin>
                <ForgeCostsDashboardPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/mezzanine/ingots"
            element={
              <FeatureRoute requireAdmin>
                <IngotsPage />
              </FeatureRoute>
            }
          />
          <Route
            path="/forge/mezzanine/anvils"
            element={
              <FeatureRoute requireAdmin>
                <AnvilsPage />
              </FeatureRoute>
            }
          />

          {/* Admin route */}
          <Route
            path="/admin"
            element={
              <FeatureRoute requireAdmin>
                <Admin />
              </FeatureRoute>
            }
          />

          {/* Suggestions — admin only */}
          <Route
            path="/suggestions"
            element={
              <FeatureRoute requireAdmin>
                <Suggestions />
              </FeatureRoute>
            }
          />

          {/* Catch-all */}
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
      <AchievementUnlockOverlay />
    </div>
  )
}

function App() {
  return (
    <Routes>
      <Route path="/kiosk" element={<KioskPage />} />
      {/* Livestream share links: the token is the credential, no login. */}
      <Route path="/watch/:token" element={<PublicWatch />} />
      <Route path="*" element={<MainLayout />} />
    </Routes>
  )
}

export default App
