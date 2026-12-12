package main

import (
	"fmt"
	"strings"
)

type text struct {
	storeLanguage                                                       string
	invalidPage, invalidAction                                          string
	overview, status, refresh, back, details, store                     string
	recent, recentTime, totalTime, owned, library, wishlist, discounted string
	search, sort, byPlaytime, byLastPlayed, byName, previous, next      string
	showing, capped                                                     string
	playStatusAll, playStatusPlayed, playStatusUnplayed                 string
	noRecent, noGames, noMatches, noFilteredMatches                     string
	noPlayedGames, noUnplayedGames, missingGame, noWishes               string
	lastPlayedRow, lastPlayedLabel, lastPlayedSteamDetail               string
	lastPlayedNever, lastPlayedUnknown                                  string
	noPrice, priceUnchecked, freeToPlay                                 string
	inGameBadge, freeBadge, unpricedBadge, pricePendingBadge            string
	achievements, noAchievements, unlocked, game, playing, unknown      string
	minutes, hoursMinutes, discount, atLeast, stale                     string
	friendsPlaying, noFriendsPlaying, moreFriendsPlaying, unknownFriend string
	invalidFriendSelection                                              string
	statusViaUnconfigured, statusViaPublic, statusViaWebAPIKey          string
	states                                                              map[string]string
	problems                                                            map[problem]string

	recentNews, noRecentNews, communityHub string
	aiBadge, composeHint                   string
	ai                                     aiText
	tabs                                   workspaceTabsText
	overviewUI                             overviewUIText
	libraryFilters                         libraryFilterText
	tonight                                tonightText
	coopUI                                 coopViewText
	achDetail                              achievementDetailText
	backlog                                backlogText
	wishTarget                             wishlistTargetText
	wishRadar                              wishlistRadarText
	wishHistory                            wishlistHistoryText
	sale                                   saleBudgetText
	recap                                  recapText
	insights                               insightsText
	memory                                 memoryText
	guide                                  setupGuideText
	storeUI                                publicStoreText
	storage                                storageText
	topics                                 topicsText
	mahjong                                mahjongText

	inboxPrice, inboxGiveaway, inboxRelease, inboxDemo, inboxRoundup string
	inboxGiveawayHint, inboxReleaseHint, inboxDemoHint               string
	inboxThreshold, inboxTarget, inboxNewLow, inboxUnits, inboxTop   string
}

type setupGuideText struct {
	// Shared links, badges, and settings path.
	settingsPath string
	openSettings string
	linkProfile  string
	linkAPIKey   string
	linkPrivacy  string
	zeroSession  string
	readOnly     string
	actionNeeded string
	privateBadge string
	keyRejected  string
	invalidID    string
	important    string
	publicBadge  string
	uncheckBadge string

	// Unconfigured onboarding guide (problemSetup).
	introSection      string
	introTitle        string
	introSubtitle     string
	tierNoKeyLabel    string
	tierNoKeyValue    string
	tierWithKeyLabel  string
	tierWithKeyValue  string
	step1Section      string
	step1Title        string
	step1Detail       string
	step2Section      string
	step2PublicBadge  string
	step2PublicTitle  string
	step2PublicDetail string
	step2KeyBadge     string
	step2KeyTitle     string
	step2KeyDetail    string
	step3Section      string
	step3PublicTitle  string
	step3PublicDetail string
	step3PlayTitle    string
	step3PlayDetail   string
	step4Section      string
	step4Title        string
	step4Detail       string

	// Public / zero-API-key mode banner (SteamID64 without steam_api_key).
	publicTitle        string
	publicSubtitle     string
	publicActiveBadge  string
	publicUnlockTitle  string
	publicUnlockDetail string

	// Targeted recovery: problemKeyRequiredForVanity.
	vanityTitle     string
	vanitySubtitle  string
	vanityOptABadge string
	vanityOptATitle string
	vanityOptADesc  string
	vanityOptBBadge string
	vanityOptBTitle string
	vanityOptBDesc  string

	// Targeted recovery: problemPrivate & problemGameDetails.
	privacySectionTitle    string
	privacyProfileTitle    string
	privacyProfileDetail   string
	privacyGamesTitle      string
	privacyGamesDetail     string
	privacyPlaytimeTitle   string
	privacyPlaytimeDetail  string
	gameDetailsCompactHint string

	// Targeted recovery: problemKey.
	keyTitle          string
	keySubtitle       string
	keyCheckTitle     string
	keyCheckDetail    string
	keySettingsTitle  string
	keySettingsDetail string

	// Targeted recovery: problemInvalidID.
	invalidIDTitle          string
	invalidIDSubtitle       string
	invalidIDFormatsTitle   string
	invalidIDFormatsDetail  string
	invalidIDSettingsTitle  string
	invalidIDSettingsDetail string

	// Compact steam-summary overview card states.
	cardSetupTitle      string
	cardSetupDetail     string
	cardSetupBadge      string
	cardPublicFooter    string
	cardPrivateFooter   string
	cardVanityTitle     string
	cardVanityDetail    string
	cardVanityBadge     string
	cardKeyTitle        string
	cardKeyDetail       string
	cardKeyBadge        string
	cardInvalidIDTitle  string
	cardInvalidIDDetail string
	cardInvalidIDBadge  string
	cardCountryTitle    string
	cardCountryDetail   string
	cardCountryBadge    string
}

type publicStoreText struct {
	connectSection            string
	connectTitle              string
	connectSubtitle           string
	connectToday              string
	connectLibrary            string
	publicStoreBadge          string
	setupSteps                string
	searchPlaceholder         string
	recommend                 string
	searchSection             string
	searchSectionQuery        string
	filteredSectionTitle      string
	noSearchResults           string
	noFilterResults           string
	clearSearch               string
	resetFilters              string
	searchUnavailable         string
	specialsSection           string
	topSellersSection         string
	comingSoonSection         string
	newReleasesSection        string
	freeSection               string
	highlightsSection         string
	highlightsEmpty           string
	categoryEmpty             string
	retry                     string
	catSpecials               string
	catTopSellers             string
	catComingSoon             string
	catNewReleases            string
	catFree                   string
	platformAll               string
	platformDeck              string
	tagAll                    string
	tagCoop                   string
	tagRoguelike              string
	tagRPG                    string
	tagIndie                  string
	eventsSection             string
	eventsFooter              string
	eventActiveOne            string
	eventActiveMany           string
	eventUpcomingOne          string
	eventUpcomingMany         string
	eventSpringSale           string
	eventSummerSale           string
	eventAutumnSale           string
	eventWinterSale           string
	eventNextFest             string
	eventFallbackSale         string
	detailTitle               string
	openStorePageBtn          string
	aboutSection              string
	showFullAbout             string
	collapseAbout             string
	screenshotsSection        string
	screenshotLabel           string
	reviewsLabel              string
	reviewsCountOne           string
	reviewsCountMany          string
	noReviews                 string
	deckLabel                 string
	deckVerified              string
	deckPlayable              string
	deckUnsupported           string
	deckUnknown               string
	compareRegionsBtn         string
	hideRegionsBtn            string
	regionalSection           string
	regionalTableCaption      string
	regionalPartialNote       string
	colRegion                 string
	colFinalPrice             string
	colOriginalPrice          string
	colDiscount               string
	regionNames               map[string]string
	metadataSection           string
	developers                string
	publishers                string
	genres                    string
	features                  string
	languages                 string
	dlcLabel                  string
	dlcCountOne               string
	dlcCountMany              string
	dlcHint                   string
	featSinglePlayer          string
	featMultiplayer           string
	featOnlineCoop            string
	featLocalCoop             string
	featCoop                  string
	featControllerFull        string
	featControllerPartial     string
	featAchievements          string
	featCloud                 string
	featWorkshop              string
	featTradingCards          string
	pcReqSection              string
	pcReqMinimum              string
	pcReqRecommended          string
	releaseDate               string
	platforms                 string
	targetDesc                string
	accountTargetDesc         string
	confirmClearTarget        string
	detailFallbackNote        string
	inLibraryBadge            string
	onWishlistBadge           string
	ownershipOwnedNote        string
	ownershipWishlistNote     string
	tabOverview               string
	tabAbout                  string
	tabMedia                  string
	reviewsPosNegFmt          string
	regionalLocalCurrencyNote string
	regionalSortedNote        string
}

type aiText struct {
	discoveryReady, libraryReady      string
	connectorOff, promptOff, toolsOff string
	discoveryOff, guideOff            string
	unknown, publishFailed            string
}

type workspaceTabsText struct {
	overview, library, wishlist, store, topics, insights, settings string
}

type overviewUIText struct {
	playingCount, dealsSpotlight, viewAllWishlist, recommend string
	nowPlayingSection, continueSection, focusNoRecent        string
	exploreStore, exploreStoreHint                           string
	tonightLink, updatesLink, updatesPrompt, updatesHint     string
	guidesTitle, progressTitle, addedPlaytime, addedGames    string
	guideAction, discoverSection                             string
}

type libraryFilterText struct {
	backlogLabel                                                string
	backlogAll, backlogPlaying, backlogCompleted, backlogPaused string
	backlogWant, backlogUnmarked                                string
	ratingAll, ratingRated, rating4Plus                         string
	tagLabel, tagAll                                            string
	applyFilters, clearFilters                                  string
}

type tonightText struct {
	title, subtitle                                            string
	budgetLabel, budget30m, budget2h, budget3h                 string
	moodLabel, moodContinue, moodBacklog, moodShort, moodFresh string
	picksSection, noPicks, recommend                           string
	shuffleBtn, actionsSection, batchFooterFmt                 string
}

type coopViewText struct {
	pick, choose, compare, selected, included, skipped, unavailable, solo, emptyMode, multiplayer, coop, localCoop, groupPlayed string
	title, titleWithFriend, subtitle                                                                                            string
	sharedCount, coopCount, listSection                                                                                         string
	combinedTime, everyonePlayed, coopUnknown                                                                                   string
	noSharedGames, privateLibrary                                                                                               string
	friendsRadarTitle, friendsTapHint                                                                                           string
	noActiveFriends, moreActiveFriends                                                                                          string
	modeLabel, modeAll, modeOnlineCoop                                                                                          string
	modePvP, modeLocal, lanCoop                                                                                                 string
}

type achievementDetailText struct {
	pin, unpin, pinned            string
	pinLimit, sprintTargets       string
	easiestLocked, recentUnlocked string
	hiddenTitle, hiddenDetail     string
	unlockedOn                    string
	nextSprint, perfected         string
	remainingFmt                  string
}

type recapText struct {
	coverage, noStatus                             string
	title, period, invalidArgs, noBaseline, window string
	topGames, addedTime, newGames, annotations     string
	progress, backlog, movedInto, consumption      string
	periods                                        map[recapPeriod]string
}

type insightsText struct {
	tabRecap, tabAchievements, tabValue string

	hoursUnit             string
	trendTitle            string
	trendSeries           string
	trendFooter           string
	topGamesSeries        string
	backlogConsumedDetail string

	achTitle                string
	achScannedLabel         string
	achCoverage, achUnknown string
	achCandidateDetail      string
	achUnlockedLabel        string
	achCompletionDetail     string
	achPerfectedLabel       string
	achSprintLabel          string
	achScopeHint            string
	achPartialNotice        string
	perfectedTitle          string
	perfectedSubtitle       string
	perfectedEmpty          string
	perfectedEmptyDetail    string
	sprintTitle             string
	sprintSubtitle          string
	sprintPinned            string
	sprintLeftBadge         string
	sprintClickHint         string
	sprintEmpty             string
	sprintEmptyDetail       string

	valueTitle             string
	valuePricedLabel       string
	valueUnpricedDetail    string
	valueKnownTotalLabel   string
	valueRegionDetail      string
	valueBestRateLabel     string
	valueRankedLabel       string
	valueMinPlaytimeDetail string
	hydrateValueButton     string
	hydrateValueToast      string
	valueCacheNote         string
	valueAllCachedNote     string
	valueRankingTitle      string
	valueBestBadge         string
	valueRankingFooter     string
	valueEmptyTitle        string
	valueEmptyDetail       string
	achCompletionGauge     string
	achPerfectedGauge      string
	valueColGame           string
	valueColHours          string
	valueColPrice          string
	valueColRate           string
	valueTableCaption      string
}

type memoryText struct {
	favorites, genres, backlog, annotations, playing, recent string
	topRated, lowRated, dropped, lastPlayed                  string
	milestone, completed, achievements, hours, separator     string
}

type backlogText struct {
	title, annotation, status, statusUnset, rating, unrated          string
	note, tags, unmarked, overlap                                    string
	updatedAt, updatedAtUnknown                                      string
	notePlaceholder, noteDetail, tagsPlaceholder, tagsDetail         string
	invalidNote, invalidTags, invalidRating                          string
	editBtn, addBtn, cancelEdit                                      string
	save, clear, confirmClear, saved, cleared, accountChanged        string
	activity                                                         map[string]string
	statuses                                                         map[BacklogStatus]string
	pickFamiliar, pickRecent, pickTime, pickPlaying, pickQueued      string
	pickPaused, pickUnplayed, pickTried, pickLongTerm, pickCompleted string
	pickRating, pickTags                                             string
}

type saleBudgetText struct {
	title, amount, calculate, collapse, changed, invalid, order string
	total, left, saved, excluded, unknown, empty                string
}

type wishlistTargetText struct {
	watchList, watchAdd, watchSave, watchRemove, watchOnly, watchOff  string
	detailTitle, marketOverview, currentPrice, observedLow, noHistory string
	regionCurrency, viewInStore, comingSoon, unreleasedHint, unpriced string
	wasPriceDiscount, sectionTitle, description, legacyHint           string
	priceLabel, placeholder, inputDetail, save, clear, confirmClear   string
	savedToast, cleared, invalidPrice, accountChanged                 string
	currencyChanged, savedDevice, savedOnly, unverified               string
	monitoring, paused                                                string
	rowHint, metBadge, metBannerTitle, metBannerDetail                string
	editBtn, setBtn, reconfirmBtn, cancelEdit                         string
	reconfirmBadge, monitoringBadge, pausedBadge, savedBadge          string
	statusLabel, sideInfoTitle, sampleRangeLabel                      string
}

type wishlistRadarText struct {
	sectionTitle     string
	statTotal        string
	statDiscounted   string
	statTargetMet    string
	statLocalLow     string
	statFree         string
	noDealsHint      string
	localLowBadge    string
	tiedLowBadge     string
	giveawayBadge    string
	filterAll        string
	filterDiscounted string
	filterTargetMet  string
	filterHasTarget  string
	emptyDiscounted  string
	emptyTargetMet   string
	emptyHasTarget   string
}

type wishlistHistoryText struct {
	sectionTitle     string
	scope            string
	lowDetail        string
	observedSeries   string
	targetSeries     string
	chartDetail      string
	collectingTitle  string
	collectingDetail string
	targetPrice      string
	notSet           string
	setTargetHint    string
	targetMetBelow   string
	targetGap        string
	currencyMismatch string
	observations     string
	obsNone          string
	obsSingle        string
	obsRange         string
}

type storageGroupText struct {
	title    string
	subtitle string
}

type storageText struct {
	title            string
	subtitle         string
	totalLocal       string
	essentialData    string
	protectedDetail  string
	cacheUsed        string
	cacheUsageLabel  string
	ofLimitFmt       string
	clearCache       string
	confirmClear     string
	clearedNotice    string
	clearFailed      string
	adjustLimit      string
	essentialSection string
	essentialFooter  string
	cacheSection     string
	cacheFooter      string
	entryOne         string
	entryMany        string
	fileOne          string
	fileMany         string
	essentialGroups  map[string]storageGroupText
	cacheGroups      map[string]storageGroupText
}

type topicsText struct {
	hubTitle                string
	hubSubtitle             string
	localBadge              string
	featuredSection         string
	libraryGallerySection   string
	customSection           string
	readyBadge              string
	pin, unpin, pinned      string
	resumeFmt               string
	featuredBadge           string
	mahjongTableBadge       string
	mahjongFeaturedSubtitle string
	featuredEnterHint       string
	libraryTilePlaytimeFmt  string
	storeUnavailable        string
	countsFmt               string
	updatedOn               string
	appIDLabel              string
	appIDPlaceholder        string
	appIDDetail             string
	gameNameLabel           string
	gameNamePlaceholder     string
	buildCustomBtn          string
	composeFooter           string
	invalidAppID            string
	contextSaveFailed       string

	gameHubTitle             string
	gameInfoTitle            string
	inLibraryBadge           string
	noGuideStatus            string
	playtimeLabel            string
	recentPlaytimeLabel      string
	guideContentsLabel       string
	openTopicBtn             string
	openGameHubBtn           string
	openMahjongHubBtn        string
	buildTopicBtn            string
	refreshWithAI            string
	playtimeBadgeFmt         string
	landingSubtitle          string
	landingGuideHint         string
	mahjongLandingSubtitle   string
	landingActionsTitle      string
	landingStoreDetail       string
	landingPlaytimeTitle     string
	landingPlaytimeDetailFmt string

	mahjongShowcaseTitle        string
	mahjongPracticeSection      string
	mahjongGuideSection         string
	mahjongWebEnterTableBtn     string
	mahjongWebStandardTitle     string
	mahjongWebStandardSubtitle  string
	mahjongNativeTrainerBtn     string
	mahjongNativeAnalyzerTitle  string
	mahjongNativeAnalyzerDetail string
	mahjongBestStreakFmt        string

	modeSections string
	modeTables   string
	modeDrills   string
	modeSources  string

	patchStaleBadge string
	patchStaleTitle string

	sectionsListTitle string
	activeSection     string
	noSections        string
	sectionKinds      map[string]string

	wikiSearchLabel       string
	wikiSearchBtn         string
	wikiSearchPlaceholder string
	wikiQueryBannerFmt    string
	wikiClearSearch       string
	noTables              string
	noTableMatches        string
	tableTruncatedFmt     string
	tableTagsFmt          string

	noDrills           string
	drillQuestionLabel string
	drillAttemptsLabel string
	drillAccuracyLabel string
	drillPerItemFmt    string
	drillDifficultyFmt string
	drillCorrectBadge  string
	drillYourPickBadge string
	drillCorrectTitle  string
	drillWrongTitle    string
	drillCorrectToast  string
	drillWrongToast    string
	drillPrevBtn       string
	drillNextBtn       string
	drillsListTitle    string
	drillActiveBadge   string
	drillAttemptFailed string

	sourcesTitle       string
	noSources          string
	manageTitle        string
	metaAppID          string
	metaUpdated        string
	metaSyncedNews     string
	metaTags           string
	metaModules        string
	openGameDetailBtn  string
	deleteTopicBtn     string
	confirmDeleteTopic string
	deletedToast       string
	deleteFailed       string
}

type mahjongText struct {
	hubStatsFmt string

	pageTitle    string
	pageSubtitle string
	modeTrainer  string
	modeAnalyzer string

	statAttempts        string
	statHitRate         string
	statStreak          string
	statBestStreak      string
	statShanten         string
	statBestDiscard     string
	statBestUkeire      string
	statVisibleDeducted string

	handSectionTitle   string
	mpszCodeLabel      string
	tiles14Badge       string
	tiles13Badge       string
	suitMan            string
	suitPin            string
	suitSou            string
	suitHonors         string
	shantenAgari       string
	shantenAgariShort  string
	shantenTenpai      string
	shantenTenpaiShort string
	shanten1           string
	shanten2           string
	shanten3           string
	nShantenFmt        string

	pickDiscardTitle      string
	pickDiscardFooter     string
	discardChoiceFmt      string
	discardChoiceMultiFmt string

	resultSectionTitle       string
	bestBadge                string
	suboptimalBadge          string
	feedbackOptimalTitle     string
	feedbackOptimalDetail    string
	feedbackSuboptimalTitle  string
	feedbackSuboptimalDetail string
	optimalToast             string
	suboptimalToast          string
	recordFailed             string
	yourPickTag              string

	colDiscard             string
	colShanten             string
	colUkeire              string
	colUkeireTiles         string
	colRemaining           string
	ukeireCountFmt         string
	analyzerTableCaption   string
	analyzerVisibleCaption string

	nextHandBtn      string
	analyzeInWWYDBtn string
	askAIBtn         string
	reviewRequires14 string

	missedSectionTitle   string
	missedRowSubtitleFmt string
	retryLabel           string

	analyzerFormTitle       string
	handInputLabel          string
	handInputPlaceholder    string
	handInputDetail         string
	visibleInputLabel       string
	visibleInputPlaceholder string
	visibleInputDetail      string
	analyzeBtn              string
	clearBtn                string
	analyzerEmptyTitle      string
	analyzerEmptyDetail     string
	analyzerResultTitle     string
	visibleDeductedNote     string
	hand13Note              string
	invalidInputBadge       string
	invalidInputTitle       string
	invalidInputDetailFmt   string

	presetsTitle       string
	presetBtnFmt       string
	presetShapeTitle   string
	presetChiitoiTitle string
	presetKokushiTitle string
}

func (s *storageText) entryCount(n int) string {
	if n == 1 && s.entryOne != "" {
		return fmt.Sprintf(s.entryOne, n)
	}
	return fmt.Sprintf(s.entryMany, n)
}

func (s *storageText) fileCount(n int) string {
	if n == 1 && s.fileOne != "" {
		return fmt.Sprintf(s.fileOne, n)
	}
	return fmt.Sprintf(s.fileMany, n)
}

func (t *backlogText) bucketTitle(bucket string) string {
	if title := t.activity[bucket]; title != "" {
		return title
	}
	return t.statuses[BacklogStatus(bucket)]
}

var english = text{
	storeLanguage: "english",
	invalidPage:   "Invalid Steam page state.", invalidAction: "Invalid Steam page action.",
	overview: "Steam overview", status: "Player status", refresh: "Refresh", back: "Back",
	details: "Game details", store: "Open in Steam Store",
	recent: "Recently played", recentTime: "Last 2 weeks", totalTime: "Total playtime", owned: "Owned games",
	library: "Game library", wishlist: "Wishlist", discounted: "Wishlist discounts",
	search: "Search your library", sort: "Sort library",
	byPlaytime: "Playtime", byLastPlayed: "Last played", byName: "Name",
	playStatusAll: "All", playStatusPlayed: "Played", playStatusUnplayed: "Unplayed 0m",
	previous: "Previous", next: "Next", showing: "%d–%d of %d", capped: "This snapshot includes %d of %d titles.",
	noRecent: "No games played in the last two weeks.", noGames: "No owned games are visible.",
	noMatches: "No games match this search.", noFilteredMatches: "No games match this search and filter.",
	noPlayedGames: "No played games in your library yet.", noUnplayedGames: "No unplayed (0 min) games in your library.",
	lastPlayedRow: "Last played %s", lastPlayedLabel: "Last played", lastPlayedSteamDetail: "Steam (UTC)",
	lastPlayedNever: "Never played", lastPlayedUnknown: "Not recorded",
	missingGame: "This game is unavailable in the current list.",
	noWishes:    "The wishlist is empty.", noPrice: "No price listed in this region.", priceUnchecked: "Price unavailable.", freeToPlay: "Free to play",
	inGameBadge: "In game", freeBadge: "Free", unpricedBadge: "Unpriced", pricePendingBadge: "Pending",
	achievements: "Achievements", noAchievements: "Steam lists no achievements for this game.", unlocked: "%d of %d unlocked",
	game: "App %d", playing: "Playing %s", unknown: "Status unavailable",
	recentNews: "Recent official updates", noRecentNews: "No recent official game updates were found.",
	communityHub: "Steam Community Hub",
	aiBadge:      "AI",
	composeHint:  "Guide skill enabled. Opens a new Persona conversation with an editable draft.",
	ai: aiText{
		discoveryReady: "Research tools and discovery skill enabled. Opens a new Persona conversation with an editable draft.",
		libraryReady:   "Uses your library, not the Store. Opens a new Persona conversation with an editable draft.",
		connectorOff:   "Steam connector is off. Open Steam settings to enable it under Contributions.",
		promptOff:      "Quick prompt is off. Open Steam settings to enable it under Contributions.",
		toolsOff:       "Research tools are off. Open Steam settings to enable them, then check the discovery skill under Contributions.",
		discoveryOff:   "Research tools are on, but the discovery skill is off. Open Steam settings to enable it under Contributions.",
		guideOff:       "Guide skill is off. Open Steam settings to enable it under Contributions.",
		unknown:        "Skill status is unknown. Open Steam settings to check Contributions.",
		publishFailed:  "Skill could not be published. Open Steam settings and check the extension.",
	},
	tabs: workspaceTabsText{
		overview: "Today",
		library:  "Library",
		wishlist: "Wishlist",
		store:    "Discover",
		topics:   "My guides",
		insights: "Insights & recap",
		settings: "Steam settings",
	},
	overviewUI: overviewUIText{
		playingCount:      "Playing",
		dealsSpotlight:    "Notable wishlist deals",
		viewAllWishlist:   "All wishlist",
		recommend:         "Discover new games with AI",
		nowPlayingSection: "Playing now",
		continueSection:   "Jump back in",
		focusNoRecent:     "Pick your next game",
		exploreStore:      "Explore Steam Store",
		exploreStoreHint:  "Browse specials, top sellers, and upcoming releases.",
		tonightLink:       "Filter & shuffle",
		updatesLink:       "All updates",
		updatesPrompt:     "Check recent official updates",
		updatesHint:       "Patch notes and announcements for your games.",
		guidesTitle:       "Recent guides",
		progressTitle:     "Recent progress",
		addedPlaytime:     "Added playtime",
		addedGames:        "+%d new",
		guideAction:       "Guide",
		discoverSection:   "Discover more",
	},
	libraryFilters: libraryFilterText{
		backlogLabel:     "Progress status",
		backlogAll:       "All",
		backlogPlaying:   "Playing",
		backlogCompleted: "Completed",
		backlogPaused:    "Paused",
		backlogWant:      "Want",
		backlogUnmarked:  "Unmarked",
		ratingAll:        "All ratings",
		ratingRated:      "Rated",
		rating4Plus:      "4★+",
		tagLabel:         "Local tag",
		tagAll:           "All tags",
		applyFilters:     "Apply filters",
		clearFilters:     "Reset filters",
	},
	tonight: tonightText{
		title:          "Tonight's Pick",
		subtitle:       "Instant picks from your library based on your playtime and progress.",
		recommend:      "Ask AI to pick from your library",
		budgetLabel:    "Time budget",
		budget30m:      "30m",
		budget2h:       "90m",
		budget3h:       "3h",
		moodLabel:      "Mood",
		moodContinue:   "Continue",
		moodBacklog:    "Backlog",
		moodShort:      "Quick",
		moodFresh:      "Fresh",
		picksSection:   "Top picks for tonight",
		noPicks:        "No matching games in your visible library for this mood.",
		shuffleBtn:     "Another set",
		actionsSection: "More options",
		batchFooterFmt: "Set %d of %d",
	},
	coopUI: coopViewText{
		pick: "Choose friends", choose: "Choose 1–4 friends", compare: "Compare libraries", selected: "Selected", included: "Compared with %d of %d friends", skipped: "Skipped: %s · %s", unavailable: "Library unavailable", solo: "Single-player", emptyMode: "No matches on this page.", multiplayer: "Multiplayer", coop: "Co-op", localCoop: "Local Co-op", groupPlayed: "All played",
		title:             "Shared co-op games",
		titleWithFriend:   "Shared with %s",
		subtitle:          "Shared ownership, with modes listed by the Steam Store.",
		sharedCount:       "Shared games",
		coopCount:         "Multiplayer on this page",
		listSection:       "Games in common",
		combinedTime:      "Combined %s",
		everyonePlayed:    "Both played",
		coopUnknown:       "Unclassified",
		noSharedGames:     "No games in common across the visible libraries.",
		privateLibrary:    "This friend's Steam game library is private or unavailable.",
		friendsRadarTitle: "Friends Radar",
		friendsTapHint:    "Tap a friend to view shared co-op games.",
		noActiveFriends:   "No friends are currently online or in game.",
		moreActiveFriends: "More friends are online or in game.",
		modeLabel:         "Mode",
		modeAll:           "All",
		modeOnlineCoop:    "Online Co-op",
		modePvP:           "PvP",
		modeLocal:         "Local",
		lanCoop:           "LAN Co-op",
	},
	achDetail: achievementDetailText{
		easiestLocked:  "Easiest locked achievements",
		pin:            "Pin for sprint",
		unpin:          "Unpin",
		pinned:         "Pinned",
		pinLimit:       "Unpin a target first. Each game can have up to %d pinned achievements.",
		sprintTargets:  "Sprint targets and other locked achievements",
		recentUnlocked: "Recently unlocked",
		hiddenTitle:    "Hidden achievement",
		hiddenDetail:   "Unlock to reveal details",
		unlockedOn:     "Unlocked %s",
		nextSprint:     "Next easiest",
		perfected:      "100% Perfected",
		remainingFmt:   "%d left",
	},
	sale: saleBudgetText{
		title: "Sale budget", amount: "Budget (%s)", calculate: "Plan purchases", collapse: "Collapse", changed: "Store currency changed. Enter a new budget.", invalid: "Enter a positive budget with up to two decimal places.", order: "Next in list order",
		total: "Total (%d games)", left: "Remaining", saved: "Savings", excluded: "Excluded: %d free · %d unpriced · %d other currencies.", unknown: "%d missing original prices are not counted toward savings.", empty: "No priced games fit this budget.",
	},
	wishTarget: wishlistTargetText{
		watchList: "Local price watchlist", watchAdd: "Watch price locally", watchSave: "Save and watch locally", watchRemove: "Stop watching",
		watchOnly: "Tracking prices and discounts", watchOff: "Local prices refresh here. Background alerts are off.",
		detailTitle:      "Wishlist game",
		marketOverview:   "Price & store info",
		currentPrice:     "Current price",
		observedLow:      "Lowest recorded here",
		noHistory:        "No local history",
		regionCurrency:   "Store region / currency",
		viewInStore:      "View in Steam Store",
		comingSoon:       "Coming soon",
		unreleasedHint:   "Not yet released; you can preset a target price",
		unpriced:         "No price listed",
		wasPriceDiscount: "Was %s · %d%% off",
		sectionTitle:     "Target price alert",
		description:      "Save a target to highlight matching prices here. Turn on Steam Inbox events for background wishlist checks.",
		legacyHint:       "Currently loaded from legacy settings; saving stores it locally for this account.",
		priceLabel:       "Target alert price (%s)",
		placeholder:      "e.g. 99 or 19.99",
		inputDetail:      "Enter a positive amount in %s (up to two decimal places).",
		save:             "Save target price",
		clear:            "Clear target price",
		confirmClear:     "Remove the target price alert for this wishlist game?",
		savedToast:       "Target price saved (≤ %s).",
		cleared:          "Target price cleared.",
		invalidPrice:     "Enter a positive target price with at most two decimal places (for example, 99 or 19.99).",
		accountChanged:   "Your Steam account changed. Reopen this game to update its target price.",
		currencyChanged:  "The Store currency changed. Reopen this game and enter a target in the new currency.",
		savedDevice:      "Saved only on this device. No Steam account is connected for background alerts.",
		savedOnly:        "Saved only. This game is not on the wishlist checked by Steam Inbox.",
		unverified:       "Paused · Your target is saved, but the wishlist could not be verified.",
		monitoring:       "Monitoring · Steam Inbox checks this target during price updates.",
		paused:           "Paused · Your target is saved. Turn on Steam Inbox events to monitor it.",
		rowHint:          "Target ≤ %s",
		metBadge:         "Target met",
		metBannerTitle:   "Target price reached",
		metBannerDetail:  "Current Steam Store price is at or below your target (%s).",
		editBtn:          "Edit target price",
		setBtn:           "Set target price",
		reconfirmBtn:     "Reconfirm target in %s",
		cancelEdit:       "Cancel",
		reconfirmBadge:   "Reconfirm",
		monitoringBadge:  "Monitoring",
		pausedBadge:      "Paused",
		savedBadge:       "Saved",
		statusLabel:      "Alert status",
		sideInfoTitle:    "Wishlist info",
		sampleRangeLabel: "Recorded range",
	},
	wishRadar: wishlistRadarText{
		sectionTitle:     "Deal Radar spotlight",
		statTotal:        "Wishlist",
		statDiscounted:   "Discounted",
		statTargetMet:    "Target met",
		statLocalLow:     "New recorded lows",
		statFree:         "Free / Giveaway",
		noDealsHint:      "No active wishlist deals right now. Open any game below to set a target price.",
		localLowBadge:    "New recorded low",
		tiedLowBadge:     "Tied recorded low",
		giveawayBadge:    "Free",
		filterAll:        "All",
		filterDiscounted: "Discounted",
		filterTargetMet:  "Target met",
		filterHasTarget:  "Has target",
		emptyDiscounted:  "No wishlist games are currently discounted.",
		emptyTargetMet:   "No wishlist games have reached your target price yet.",
		emptyHasTarget:   "No target prices set yet. Open any wishlist game to set one.",
	},
	wishHistory: wishlistHistoryText{
		sectionTitle:     "Local price history",
		scope:            "Only prices recorded here for this region and currency are compared. This is not Steam’s full price history.",
		lowDetail:        "First seen %s · Daily snapshots kept: %d",
		observedSeries:   "Observed price",
		targetSeries:     "Target price",
		chartDetail:      "Observed %s to %s (%s)",
		collectingTitle:  "Observing prices locally",
		collectingDetail: "A price trend chart appears after 2 or more daily snapshots in this region.",
		targetPrice:      "Target price",
		notSet:           "Not set",
		setTargetHint:    "Set below to track drops",
		targetMetBelow:   "Target met · %s below",
		targetGap:        "%s above target",
		currencyMismatch: "Paused · Reconfirm your %s target by entering and saving a new amount in %s.",
		observations:     "Snapshots",
		obsNone:          "No snapshots yet",
		obsSingle:        "Observed on %s",
		obsRange:         "%s – %s",
	},
	recap: recapText{
		title: "Playtime recap", period: "Period", invalidArgs: "Use month, quarter, year or all, with top_n from 1 to 20.",
		noBaseline: "No comparison baseline yet. A local start snapshot and a comparable library at least 24 hours later are needed to track changes automatically.",
		coverage:   "Local baseline: %d comparable games (%d then, %d now). New games' lifetime hours are excluded.", noStatus: "No comparable backlog history.",
		window: "Observed %s through %s (UTC).", topGames: "Most played in this period", addedTime: "Playtime added", newGames: "New in library",
		annotations: "Current local annotations", progress: "Backlog progress", backlog: "Backlog", movedInto: "%d moved in", consumption: "Backlog started or completed",
		periods: map[recapPeriod]string{recapMonth: "Monthly", recapQuarter: "Quarterly", recapYear: "Yearly", recapAll: "All time"},
	},
	insights: insightsText{
		tabRecap:              "Recap",
		tabAchievements:       "Achievements",
		tabValue:              "Value",
		hoursUnit:             "h",
		trendTitle:            "Library lifetime playtime",
		trendSeries:           "Total hours",
		trendFooter:           "%s → %s (UTC) · %d snapshots. Totals reflect changes in ownership, not just recent play.",
		topGamesSeries:        "Playtime",
		backlogConsumedDetail: "%d of %d backlog games started or completed",
		achTitle:              "Achievement showcase",
		achScannedLabel:       "Scanned games",
		achCoverage:           "Scanned %d / %d owned games.", achUnknown: "Owned total unavailable. Only scanned games are shown.",
		achCandidateDetail:     "Up to %d games",
		achUnlockedLabel:       "Unlocked",
		achCompletionDetail:    "%.0f%% across scanned",
		achPerfectedLabel:      "100% Perfected",
		achSprintLabel:         "Sprint games",
		achScopeHint:           "Scans up to 12 games, starting with pinned targets, then recent and most-played games.",
		achPartialNotice:       "Progress loaded for %d of %d candidate games.",
		perfectedTitle:         "100% Perfected showcase",
		perfectedSubtitle:      "%d achievements · %s",
		perfectedEmpty:         "No 100% perfected games among scanned titles yet.",
		perfectedEmptyDetail:   "Complete every achievement in a recently played or top-played game to feature it here.",
		sprintTitle:            "Achievement sprint board",
		sprintPinned:           "%d pinned",
		sprintSubtitle:         "%d / %d unlocked · %d left",
		sprintLeftBadge:        "%d left",
		sprintClickHint:        "Pinned targets come first, followed by games at least 75% complete. Open a game to adjust your targets.",
		sprintEmpty:            "No active sprints yet.",
		sprintEmptyDetail:      "Pin a locked achievement in game details or reach 75% completion to start a sprint.",
		valueTitle:             "Library value & cost per hour",
		valuePricedLabel:       "Priced paid games",
		valueUnpricedDetail:    "%d unpriced · %d free · %d priced in other currencies and excluded.",
		valueKnownTotalLabel:   "Known library value",
		valueRegionDetail:      "%s · %s (cached)",
		valueBestRateLabel:     "Best cost / hour",
		valueRankedLabel:       "Ranked games",
		valueMinPlaytimeDetail: "Played ≥ 1 h & paid",
		hydrateValueButton:     "Fetch top games' prices",
		hydrateValueToast:      "Updated cached prices for top played games (%d priced).",
		valueCacheNote:         "Value and hourly cost use cached prices for paid games in this currency only, not purchase history.",
		valueAllCachedNote:     "All visible library games have locally cached prices for this region.",
		valueRankingTitle:      "Best value ranking",
		valueBestBadge:         "Best value",
		valueRankingFooter:     "Includes paid games with cached prices and at least 1 hour played. Tap a game for full details.",
		valueEmptyTitle:        "No priced games with 1+ hour played in local cache yet.",
		valueEmptyDetail:       "Click \"Fetch top games' prices\" above to look up current Store prices for your top played games.",
		achCompletionGauge:     "Sample completion",
		achPerfectedGauge:      "Perfected in sample",
		valueColGame:           "Game",
		valueColHours:          "Hours",
		valueColPrice:          "Price",
		valueColRate:           "Cost/h",
		valueTableCaption:      "Estimates in %s using cached Store prices. Click a column header to sort.",
	},
	memory: memoryText{
		favorites: "Most-played Steam games include %s.", genres: "Frequently played Steam genres include %s, based on available Store details.",
		topRated: "Top-rated Steam games include %s.", lowRated: "Low-rated or dropped Steam games include %s.", dropped: "dropped",
		backlog:     "Visible Steam library has %d waiting or paused, %d marked playing, %d completed, and %d dropped.",
		annotations: "Local Steam annotations mark %d waiting or paused, %d playing, %d completed, and %d dropped.",
		playing:     "Currently working through %s on Steam.", recent: "Recently played %s on Steam.",
		lastPlayed: " Last played on %s (UTC).",
		milestone:  "Steam milestone for %s (%s).", completed: "marked completed", achievements: "%d/%d achievements unlocked", hours: "%d h played", separator: ", ",
	},
	guide: setupGuideText{
		settingsPath: "Settings › Extensions › Steam",
		openSettings: "Open Settings",
		linkProfile:  "Open my Steam profile",
		linkAPIKey:   "Get Steam Web API Key",
		linkPrivacy:  "Open Steam Privacy Settings",
		zeroSession:  "Zero-session",
		readOnly:     "Read-only",
		actionNeeded: "Action needed",
		privateBadge: "Private",
		keyRejected:  "Key rejected",
		invalidID:    "Invalid ID",
		important:    "Important",
		publicBadge:  "Public",
		uncheckBadge: "Uncheck",

		introSection:      "Zero-session setup",
		introTitle:        "Connect your Steam account",
		introSubtitle:     "Persona uses zero-session read-only access — no Steam account login or session token is stored on the server, avoiding remote-login security alerts.",
		tierNoKeyLabel:    "No API key",
		tierNoKeyValue:    "Wishlist, target price alerts & Store discovery",
		tierWithKeyLabel:  "With Web API key",
		tierWithKeyValue:  "Profile, library, playtime, achievements & friends",
		step1Section:      "Step 1 · Get your SteamID",
		step1Title:        "Paste your Steam profile URL or SteamID64",
		step1Detail:       "Paste your full Steam profile URL (for example, https://steamcommunity.com/profiles/7656119.../ or https://steamcommunity.com/id/yourname/), or enter your 17-digit SteamID64 or custom ID directly.",
		step2Section:      "Step 2 · Personal read-only Web API Key (optional)",
		step2PublicBadge:  "Zero API key",
		step2PublicTitle:  "Wishlist & Store research work with zero API key",
		step2PublicDetail: "With only a 17-digit SteamID64 (or /profiles/... URL), Wishlist, Target Price Alerts, and Store Game Discovery work right away.",
		step2KeyBadge:     "Full library",
		step2KeyTitle:     "Unlock library, playtime, achievements & friends",
		step2KeyDetail:    "Register a personal read-only Web API Key at Steam to unlock Profile, Owned Library, Recent Playtime, Playtime Recap, Achievements, and Friends Radar. Any domain label such as localhost works; requires a non-limited Steam account (US$5+ spend). Read-only only — creates no Steam login session.",
		step3Section:      "Step 3 · Set Steam Privacy to Public",
		step3PublicTitle:  "Set My profile and Game details to Public",
		step3PublicDetail: "Steam Web API only reads data visible under your Steam privacy settings. Set Friends List to Public too if you later enable Friends Radar.",
		step3PlayTitle:    "Uncheck \"Always keep my total playtime private\"",
		step3PlayDetail:   "Be sure to uncheck \"Always keep my total playtime private even if users can see my game details\" — otherwise Steam reports 0 or empty playtime.",
		step4Section:      "Step 4 · Save in Settings & Refresh",
		step4Title:        "Open Settings › Extensions › Steam",
		step4Detail:       "Paste your Steam profile URL or SteamID64 (and optional Web API key), save your changes, then return here and tap Refresh.",

		publicTitle:        "Public read-only mode · Wishlist & Store Research active",
		publicSubtitle:     "Zero-session public access is active — Wishlist, target price alerts, and Store discovery work without an API key.",
		publicActiveBadge:  "Wishlist active",
		publicUnlockTitle:  "Unlock full library, playtime & achievements",
		publicUnlockDetail: "Add a personal read-only Web API Key in Settings › Extensions › Steam (any domain label such as localhost works) to unlock Profile, Owned Library, Recent Playtime, Playtime Recap, Achievements, and Friends Radar. Set My profile & Game details to Public and uncheck \"Always keep my total playtime private even if users can see my game details\".",

		vanityTitle:     "Custom profile URL requires a Web API Key",
		vanitySubtitle:  "Steam requires a Web API key to resolve custom /id/ URLs or vanity names. Update Settings › Extensions › Steam using either option below:",
		vanityOptABadge: "Option A · Zero key",
		vanityOptATitle: "Switch to your 17-digit SteamID64 or /profiles/ URL",
		vanityOptADesc:  "Open your Steam profile to copy your 17-digit SteamID64 or /profiles/... URL and use Wishlist & Store Discovery immediately with zero API key.",
		vanityOptBBadge: "Option B · Full library",
		vanityOptBTitle: "Add a personal read-only Web API Key",
		vanityOptBDesc:  "Register a personal Web API key (any domain label like localhost works) to resolve your custom URL and unlock Profile, Library, Playtime, Achievements, and Friends Radar.",

		privacySectionTitle:    "Check Steam privacy settings",
		privacyProfileTitle:    "My profile → Public",
		privacyProfileDetail:   "Required so Persona can read your public Steam profile, status, and wishlist.",
		privacyGamesTitle:      "Game details → Public",
		privacyGamesDetail:     "Required to display your owned library, recent games, wishlist, and achievement progress.",
		privacyPlaytimeTitle:   "Uncheck \"Always keep my total playtime private\"",
		privacyPlaytimeDetail:  "Uncheck \"Always keep my total playtime private even if users can see my game details\" — otherwise playtime reads as 0 or empty.",
		gameDetailsCompactHint: "Set Game details to Public in Steam and uncheck \"Always keep my total playtime private even if users can see my game details\".",

		keyTitle:          "Steam rejected the Web API Key",
		keySubtitle:       "Steam refused the saved Web API key. Re-check or regenerate your personal key, then update it in Settings › Extensions › Steam.",
		keyCheckTitle:     "Verify or regenerate your personal key",
		keyCheckDetail:    "Confirm you copied the complete key without extra spaces and that it has not been revoked on Steam. You can also leave the key blank and use a 17-digit SteamID64 for public Wishlist mode.",
		keySettingsTitle:  "Update in Settings › Extensions › Steam",
		keySettingsDetail: "Save the updated Personal Steam Web API key (optional), then return here and tap Refresh.",

		invalidIDTitle:          "Check your Steam profile URL or SteamID",
		invalidIDSubtitle:       "Persona could not recognize or find that Steam account. Open your Steam profile to copy the exact URL, then update Settings › Extensions › Steam.",
		invalidIDFormatsTitle:   "Accepted formats",
		invalidIDFormatsDetail:  "https://steamcommunity.com/profiles/7656119.../ · https://steamcommunity.com/id/yourname/ · 17-digit SteamID64 · custom vanity name (with Web API key).",
		invalidIDSettingsTitle:  "Update in Settings › Extensions › Steam",
		invalidIDSettingsDetail: "Paste a valid Steam profile URL or 17-digit SteamID64, save, then return here and tap Refresh.",

		cardSetupTitle:      "Connect Steam",
		cardSetupDetail:     "Zero-session read-only setup · Tap to view guide",
		cardSetupBadge:      "Setup",
		cardPublicFooter:    "Public read-only mode · Wishlist active. Add a Web API key in Settings › Extensions › Steam for full library.",
		cardPrivateFooter:   "Profile is private · Set My profile & Game details to Public and uncheck hide total playtime.",
		cardVanityTitle:     "Custom URL needs API key",
		cardVanityDetail:    "Switch to a 17-digit SteamID64 or add a Web API key in Settings.",
		cardVanityBadge:     "Setup",
		cardKeyTitle:        "Web API key rejected",
		cardKeyDetail:       "Re-check or regenerate your key in Settings › Extensions › Steam.",
		cardKeyBadge:        "Key error",
		cardInvalidIDTitle:  "Invalid SteamID or URL",
		cardInvalidIDDetail: "Check your Steam profile URL or SteamID64 in Settings.",
		cardInvalidIDBadge:  "Check ID",
		cardCountryTitle:    "Invalid Store region",
		cardCountryDetail:   "Choose Automatic or a valid ISO country code in Settings.",
		cardCountryBadge:    "Settings",
	},
	storeUI: publicStoreText{
		connectSection:       "Public Store mode",
		connectTitle:         "Browse Steam Store · No account needed",
		connectToday:         "Read your saved guides or practice Mahjong Soul. Add a Steam profile and Web API key to see recent games here.",
		connectLibrary:       "Your guides are available without an account. To see owned games, add your Steam profile and Web API key and make your game details public.",
		connectSubtitle:      "Zero-account public Store mode — no Steam login session, zero ban risk. Paste your Steam profile URL or SteamID64 (and optional read-only Web API key) in Settings › Extensions › Steam to unlock Wishlist, Library, Playtime, and Achievements.",
		publicStoreBadge:     "Public Store",
		setupSteps:           "Setup steps",
		searchPlaceholder:    "Search Steam Store games",
		recommend:            "Find new games on Steam with AI",
		searchSection:        "Store search results",
		searchSectionQuery:   "Search · %s",
		filteredSectionTitle: "Store discovery · %s",
		noSearchResults:      "No Steam Store games matched this search.",
		noFilterResults:      "No Steam Store games matched these filters.",
		clearSearch:          "Clear search",
		resetFilters:         "Reset filters",
		searchUnavailable:    "Steam Store search is temporarily unavailable.",
		specialsSection:      "Featured specials",
		topSellersSection:    "Top sellers",
		comingSoonSection:    "Coming soon",
		newReleasesSection:   "New releases",
		freeSection:          "Free & giveaways",
		highlightsSection:    "Public Store highlights",
		highlightsEmpty:      "Steam Store highlights are temporarily unavailable. You can still search games above or tap Refresh to retry.",
		categoryEmpty:        "No Steam Store titles are listed in this category right now.",
		retry:                "Retry",
		catSpecials:          "Specials",
		catTopSellers:        "Top Sellers",
		catComingSoon:        "Coming Soon",
		catNewReleases:       "New Releases",
		catFree:              "Free",
		platformAll:          "All",
		platformDeck:         "Steam Deck",
		tagAll:               "All tags",
		tagCoop:              "Co-op",
		tagRoguelike:         "Roguelike",
		tagRPG:               "RPG",
		tagIndie:             "Indie",
		eventsSection:        "Steam Sales & Next Fest",
		eventsFooter:         "Official Steam seasonal sale and Next Fest dates (UTC).",
		eventActiveOne:       "Active · 1 day left",
		eventActiveMany:      "Active · %d days left",
		eventUpcomingOne:     "In 1 day",
		eventUpcomingMany:    "In %d days",
		eventSpringSale:      "Steam Spring Sale %s",
		eventSummerSale:      "Steam Summer Sale %s",
		eventAutumnSale:      "Steam Autumn Sale %s",
		eventWinterSale:      "Steam Winter Sale %s",
		eventNextFest:        "Steam Next Fest · %s %s",
		eventFallbackSale:    "Steam Event",
		detailTitle:          "Store game",
		openStorePageBtn:     "Steam Store Page",
		aboutSection:         "About this game",
		showFullAbout:        "Show full description",
		collapseAbout:        "Show less",
		screenshotsSection:   "Screenshots",
		screenshotLabel:      "Screenshot %d",
		reviewsLabel:         "Player reviews",
		reviewsCountOne:      "1 review",
		reviewsCountMany:     "%s reviews",
		noReviews:            "No reviews yet",
		deckLabel:            "Steam Deck",
		deckVerified:         "Verified",
		deckPlayable:         "Playable",
		deckUnsupported:      "Unsupported",
		deckUnknown:          "Unknown",
		compareRegionsBtn:    "Compare regional prices (CN / HK / JP / US)",
		hideRegionsBtn:       "Hide regional prices",
		regionalSection:      "Regional price comparison",
		regionalTableCaption: "Live Steam Store prices across major regions.",
		regionalPartialNote:  "Some regional quotes are cached or temporarily unavailable.",
		colRegion:            "Region",
		colFinalPrice:        "Final price",
		colOriginalPrice:     "Original",
		colDiscount:          "Discount",
		regionNames: map[string]string{
			"CN": "China (CN)",
			"HK": "Hong Kong (HK)",
			"JP": "Japan (JP)",
			"US": "United States (US)",
		},
		metadataSection:           "Game details",
		developers:                "Developers",
		publishers:                "Publishers",
		genres:                    "Genres",
		features:                  "Key features",
		languages:                 "Supported languages",
		dlcLabel:                  "Downloadable content (DLC)",
		dlcCountOne:               "1 DLC",
		dlcCountMany:              "%d DLCs",
		dlcHint:                   "Available add-ons and expansions on Steam Store",
		featSinglePlayer:          "Single-player",
		featMultiplayer:           "Multi-player",
		featOnlineCoop:            "Online Co-op",
		featLocalCoop:             "Local Co-op",
		featCoop:                  "Co-op",
		featControllerFull:        "Full Controller Support",
		featControllerPartial:     "Partial Controller Support",
		featAchievements:          "Steam Achievements",
		featCloud:                 "Steam Cloud",
		featWorkshop:              "Steam Workshop",
		featTradingCards:          "Steam Trading Cards",
		pcReqSection:              "PC system requirements",
		pcReqMinimum:              "Minimum",
		pcReqRecommended:          "Recommended",
		releaseDate:               "Release date",
		platforms:                 "Platforms",
		targetDesc:                "Saved locally on this device — no Steam account required. If the current Store price already meets your target, it is highlighted immediately here.",
		accountTargetDesc:         "Saved locally for your Steam account. If the current Store price already meets your target, it is highlighted immediately here.",
		confirmClearTarget:        "Remove the local price target for this game?",
		detailFallbackNote:        "Showing basic Store info. Open the official Steam Store page for complete details.",
		inLibraryBadge:            "In Library",
		onWishlistBadge:           "On Wishlist",
		ownershipOwnedNote:        "Already in your Steam library.",
		ownershipWishlistNote:     "On your Steam wishlist.",
		tabOverview:               "Overview",
		tabAbout:                  "About",
		tabMedia:                  "Screenshots",
		reviewsPosNegFmt:          "%s positive · %s negative",
		regionalLocalCurrencyNote: "Prices are shown in each region's local currency without cross-currency conversion.",
		regionalSortedNote:        "Sorted by %s price (lowest first).",
	},
	storage: storageText{
		title:            "Storage & cache",
		subtitle:         "Essential local data is protected. Rebuildable snapshots and cover images stay within your disk cache limit.",
		totalLocal:       "Total local data",
		essentialData:    "Essential data",
		protectedDetail:  "Protected",
		cacheUsed:        "Cache used",
		cacheUsageLabel:  "Cache limit",
		ofLimitFmt:       "of %s (%s)",
		clearCache:       "Clear cache",
		confirmClear:     "Clear rebuildable Steam snapshots and cached images? Your ratings, notes, price targets, and history will be kept.",
		clearedNotice:    "Rebuildable cache cleared. Essential data was kept.",
		clearFailed:      "Could not clear the Steam cache.",
		adjustLimit:      "Adjust cache limit",
		essentialSection: "Essential data",
		essentialFooter:  "These protected local files store your personal ratings, notes, price targets, and history. They are never removed when clearing cache or reaching the cache limit.",
		cacheSection:     "Rebuildable cache",
		cacheFooter:      "Steam serves cached snapshots first and refreshes in the background, automatically evicting the least recently used files when usage exceeds the configured limit.",
		entryOne:         "%d entry",
		entryMany:        "%d entries",
		fileOne:          "%d file",
		fileMany:         "%d files",
		essentialGroups: map[string]storageGroupText{
			"backlog":          {title: "Game statuses, ratings & notes", subtitle: "Personal backlog progress and annotations"},
			"wishlist_targets": {title: "Wishlist price targets", subtitle: "Per-game local price alert thresholds"},
			"inbox":            {title: "Inbox alert state", subtitle: "Deduplication cursors and daily alert caps"},
			"history":          {title: "Price & playtime history", subtitle: "Observed local lows and playtime recap baselines"},
			"topics":           {title: "Saved game topics", subtitle: "Local game guides, searchable Wiki tables, and drill progress"},
		},
		cacheGroups: map[string]storageGroupText{
			imageCacheDir:      {title: "Covers & avatars", subtitle: "Cached game artwork and player avatars"},
			artworkCacheGroup:  {title: "Official cover path index", subtitle: "Official game cover image index"},
			accountCacheGroup:  {title: "Account, library & recent games", subtitle: "Profile, owned library, and recent playtime snapshots"},
			wishlistCacheGroup: {title: "Wishlist & prices", subtitle: "Wishlist items and regional Store price quotes"},
			gameCacheGroup:     {title: "Achievements & official updates", subtitle: "Achievement schemas, unlock rates, and game news"},
			publicCacheGroup:   {title: "Public Store browse & search", subtitle: "Featured highlights, search results, and Store metadata"},
			friendsCacheGroup:  {title: "Friends Radar", subtitle: "Opt-in friend roster and presence snapshots"},
		},
	},
	topics: topicsText{
		hubTitle:                "Game Topics",
		hubSubtitle:             "Open a game to browse saved guides, reference tables, and practice drills.",
		localBadge:              "Saved",
		featuredSection:         "Featured & built game hubs",
		libraryGallerySection:   "From your Steam library",
		customSection:           "Create a guide for another game",
		readyBadge:              "Topic Ready",
		pin:                     "Pin guide",
		unpin:                   "Unpin guide",
		pinned:                  "Pinned",
		resumeFmt:               "Resume: %s",
		featuredBadge:           "Featured",
		mahjongTableBadge:       "Mahjong Table",
		mahjongFeaturedSubtitle: "14-tile Riichi efficiency drills & WWYD hand analyzer",
		featuredEnterHint:       "Open game workspace & build a guide",
		libraryTilePlaytimeFmt:  "Played %s",
		storeUnavailable:        "Could not read saved game topics.",
		countsFmt:               "%d chapters · %d tables · %d drills",
		updatedOn:               "Updated %s",
		appIDLabel:              "Steam Store URL or Game ID",
		appIDPlaceholder:        "e.g. 2868840",
		appIDDetail:             "Paste a Steam Store game link or enter its Steam ID.",
		gameNameLabel:           "Game name (optional)",
		gameNamePlaceholder:     "e.g. Slay the Spire 2",
		buildCustomBtn:          "Build Guide with AI",
		composeFooter:           "",
		invalidAppID:            "Enter a valid Steam Store /app/<id> link or game ID.",
		contextSaveFailed:       "Could not prepare the game guide request.",

		gameHubTitle:             "Game Topic",
		gameInfoTitle:            "Game Info",
		inLibraryBadge:           "In Library",
		noGuideStatus:            "No guide saved yet",
		playtimeLabel:            "Playtime",
		recentPlaytimeLabel:      "Last 2 weeks",
		guideContentsLabel:       "Contents",
		openTopicBtn:             "Open Topic",
		openGameHubBtn:           "Open Game Topic",
		openMahjongHubBtn:        "Open Mahjong Table & Topic",
		buildTopicBtn:            "Generate Strategy Guide with AI",
		refreshWithAI:            "Refresh Guide with AI",
		playtimeBadgeFmt:         "Played %s",
		landingSubtitle:          "No saved guide yet",
		landingGuideHint:         "Generate a tailored strategy guide, quick-reference tables, and decision drills in a new conversation, or open the store page below.",
		mahjongLandingSubtitle:   "Riichi Mahjong tile-efficiency drills & hand analyzer",
		landingActionsTitle:      "Get started",
		landingStoreDetail:       "Check current price, reviews, screenshots, and regional quotes.",
		landingPlaytimeTitle:     "View Playtime & Achievements",
		landingPlaytimeDetailFmt: "In your Steam library · %s played",

		mahjongShowcaseTitle:        "Practice & Analysis",
		mahjongPracticeSection:      "My Practice",
		mahjongGuideSection:         "Guide & More",
		mahjongWebEnterTableBtn:     "Enter 2.5D Mahjong Table",
		mahjongWebStandardTitle:     "Standard Hand Analyzer & Drills",
		mahjongWebStandardSubtitle:  "Analyze custom 14-tile hands & track saved practice stats",
		mahjongNativeTrainerBtn:     "Start Efficiency Drills",
		mahjongNativeAnalyzerTitle:  "WWYD Hand Analyzer",
		mahjongNativeAnalyzerDetail: "Evaluate any 14-tile hand and compare discard efficiency",
		mahjongBestStreakFmt:        "Best %d",

		modeSections: "Guide",
		modeTables:   "Tables",
		modeDrills:   "Drills",
		modeSources:  "Sources",

		patchStaleBadge: "Revise with AI",
		patchStaleTitle: "Update since this guide",

		sectionsListTitle: "Chapters",
		activeSection:     "Reading",
		noSections:        "No guide chapters have been saved for this topic yet.",
		sectionKinds: map[string]string{
			"overview":     "Overview",
			"builds":       "Builds",
			"tips":         "Tips",
			"achievements": "Achievements",
			"custom":       "Guide",
		},

		wikiSearchLabel:       "Keyword search",
		wikiSearchBtn:         "Search",
		wikiSearchPlaceholder: "Search Wiki tables by keyword",
		wikiQueryBannerFmt:    "Filtered Wiki tables by %q",
		wikiClearSearch:       "Clear search",
		noTables:              "No Wiki reference tables have been saved for this topic yet.",
		noTableMatches:        "No Wiki tables match %q.",
		tableTruncatedFmt:     "Showing %d of %d columns and %d of %d rows. Use keyword search to narrow results.",
		tableTagsFmt:          "Tags: %s",

		noDrills:           "No decision drills have been saved for this topic yet.",
		drillQuestionLabel: "Question",
		drillAttemptsLabel: "Attempts",
		drillAccuracyLabel: "Accuracy",
		drillPerItemFmt:    "This drill: %d/%d correct",
		drillDifficultyFmt: "Difficulty: %s",
		drillCorrectBadge:  "Correct",
		drillYourPickBadge: "Your pick",
		drillCorrectTitle:  "Correct!",
		drillWrongTitle:    "Not quite — best choice is %s.",
		drillCorrectToast:  "Correct choice recorded.",
		drillWrongToast:    "Attempt recorded. Check the explanation below.",
		drillPrevBtn:       "Previous question",
		drillNextBtn:       "Next question",
		drillsListTitle:    "All drills",
		drillActiveBadge:   "Current",
		drillAttemptFailed: "Could not record drill attempt.",

		sourcesTitle:       "Reference sources",
		noSources:          "No external reference sources have been recorded for this topic.",
		manageTitle:        "Topic details & actions",
		metaAppID:          "Steam AppID",
		metaUpdated:        "Last updated",
		metaSyncedNews:     "Synced official news",
		metaTags:           "Tags",
		metaModules:        "Modules",
		openGameDetailBtn:  "Open Game Detail",
		deleteTopicBtn:     "Delete topic",
		confirmDeleteTopic: "Delete this saved local game topic, including its guide chapters, Wiki tables, and drill stats?",
		deletedToast:       "Game topic deleted.",
		deleteFailed:       "Could not delete this game topic.",
	},
	mahjong: mahjongText{
		hubStatsFmt: "%d drills · %.0f%% hit",

		pageTitle:    "Riichi Mahjong Trainer",
		pageSubtitle: "Local deterministic shanten & ukeire calculator for Mahjong Soul / Riichi Mahjong drills and WWYD analysis.",
		modeTrainer:  "Trainer",
		modeAnalyzer: "WWYD Solver",

		statAttempts:        "Attempts",
		statHitRate:         "Optimal Hit",
		statStreak:          "Streak",
		statBestStreak:      "Best Streak",
		statShanten:         "Shanten",
		statBestDiscard:     "Best Discard",
		statBestUkeire:      "Ukeire",
		statVisibleDeducted: "Visible Deducted",

		handSectionTitle:   "Current 14-tile hand",
		mpszCodeLabel:      "MPSZ",
		tiles14Badge:       "14 tiles",
		tiles13Badge:       "13 tiles",
		suitMan:            "Manzu (m)",
		suitPin:            "Pinzu (p)",
		suitSou:            "Souzu (s)",
		suitHonors:         "Honors (z)",
		shantenAgari:       "Agari (Complete hand)",
		shantenAgariShort:  "Agari",
		shantenTenpai:      "Tenpai (0-shanten)",
		shantenTenpaiShort: "Tenpai",
		shanten1:           "1-shanten",
		shanten2:           "2-shanten",
		shanten3:           "3-shanten",
		nShantenFmt:        "%d-shanten",

		pickDiscardTitle:      "Choose your discard",
		pickDiscardFooter:     "Select the tile that maximizes tile efficiency (lowest shanten, then highest ukeire).",
		discardChoiceFmt:      "Discard %s",
		discardChoiceMultiFmt: "Discard %s (×%d)",

		resultSectionTitle:       "Discard evaluation & ukeire ranking",
		bestBadge:                "Best",
		suboptimalBadge:          "Suboptimal",
		feedbackOptimalTitle:     "Best discard: %s",
		feedbackOptimalDetail:    "%s · %d ukeire (%d kinds)",
		feedbackSuboptimalTitle:  "You cut %s — best: %s",
		feedbackSuboptimalDetail: "Yours: %s (%d ukeire) · Best: %s (%d ukeire)",
		optimalToast:             "Optimal discard! Streak updated.",
		suboptimalToast:          "Recorded. Compare ukeire counts below.",
		recordFailed:             "Could not save Mahjong drill stats.",
		yourPickTag:              "You",

		colDiscard:             "Discard",
		colShanten:             "Shanten",
		colUkeire:              "Ukeire",
		colUkeireTiles:         "Improving Tiles",
		colRemaining:           "Remaining",
		ukeireCountFmt:         "%d (%d kinds)",
		analyzerTableCaption:   "★ marks optimal discards ranked by shanten, ukeire count, and tile kinds.",
		analyzerVisibleCaption: "★ marks optimal discards · %d visible tiles deducted from remaining copies.",

		nextHandBtn:      "Next Hand",
		analyzeInWWYDBtn: "Analyze in WWYD",
		askAIBtn:         "Ask AI for Tactical Review",
		reviewRequires14: "AI tactical review requires a valid 14-tile MPSZ hand.",

		missedSectionTitle:   "Review missed hands",
		missedRowSubtitleFmt: "%s · Tap to retry in Trainer",
		retryLabel:           "Retry",

		analyzerFormTitle:       "Custom MPSZ WWYD Analyzer",
		handInputLabel:          "Hand (13 or 14 tiles, MPSZ)",
		handInputPlaceholder:    "e.g. 12345m234p6789s55z (0m/0p/0s = red 5)",
		handInputDetail:         "Suits: m=man, p=pin, s=sou, z=honors (1–7z). Red fives 0m/0p/0s supported.",
		visibleInputLabel:       "Visible tiles (optional)",
		visibleInputPlaceholder: "e.g. 33m666m (discards, melds, dora indicators)",
		visibleInputDetail:      "Deducts already-visible copies from remaining ukeire counts.",
		analyzeBtn:              "Analyze Hand",
		clearBtn:                "Clear",
		analyzerEmptyTitle:      "Enter a hand or pick a preset",
		analyzerEmptyDetail:     "Paste any 13- or 14-tile MPSZ hand above, or tap one of the classic WWYD hands below for instant local ukeire rankings.",
		analyzerResultTitle:     "Analysis result",
		visibleDeductedNote:     "Deducted %d visible tiles (%s) from remaining ukeire counts.",
		hand13Note:              "13-tile hand: showing exact shanten and improving draws. Add a 14th drawn tile for full WWYD discard ranking and AI tactical review.",
		invalidInputBadge:       "Invalid MPSZ",
		invalidInputTitle:       "Could not parse hand input",
		invalidInputDetailFmt:   "Check your MPSZ hand or visible tiles: %s",

		presetsTitle:       "Classic WWYD examples",
		presetBtnFmt:       "%s — %s",
		presetShapeTitle:   "1-shanten shape",
		presetChiitoiTitle: "Chiitoi vs Standard (red 5)",
		presetKokushiTitle: "Kokushi Musou",
	},
	inboxPrice: "Wishlist price alert", inboxGiveaway: "100% off", inboxRelease: "Released on Steam", inboxDemo: "Demo available",
	inboxRoundup: "Top wishlist deals", inboxGiveawayHint: "Check the Steam Store page to claim this limited-time offer.",
	inboxReleaseHint: "This wishlist game has launched. Open its Steam Store page for details.", inboxDemoHint: "Open the Steam Store page to try the free demo.",
	inboxThreshold: "At least %d%% off", inboxTarget: "Target price reached", inboxNewLow: "New locally observed low",
	inboxUnits: "%d Steam price units in %s", inboxTop: "%d wishlist games on sale in %s. Top %d offers.",
	minutes: "%d min", hoursMinutes: "%d h %d min", discount: "%d%% off", atLeast: "%d+", stale: "Showing cached data.",
	friendsPlaying: "Friends in game", noFriendsPlaying: "No friends with visible in-game activity.",
	moreFriendsPlaying: "More friends are playing.", unknownFriend: "Steam friend",
	invalidFriendSelection: "Select a friend by 17-digit SteamID64 or exact nickname, or provide 1–5 distinct SteamID64s.",
	statusViaUnconfigured:  "Public Store research (account not configured)",
	statusViaPublic:        "Public read-only (no sign-in session · wishlist & research)",
	statusViaWebAPIKey:     "Web API key (read-only · no sign-in session)",
	states: map[string]string{
		"offline": "Offline", "online": "Online", "busy": "Busy", "away": "Away",
		"snooze": "Snoozing", "looking_to_trade": "Looking to trade", "looking_to_play": "Looking to play", "invisible": "Invisible",
	},
	problems: map[problem]string{
		problemSetup:                "Enter your Steam profile URL or SteamID64 in Settings › Extensions › Steam.",
		problemKeyRequired:          "Add a personal Steam Web API key in Settings › Extensions › Steam to read your profile, library, recent games, achievements and friends.",
		problemKeyRequiredForVanity: "Enter a 17-digit SteamID64 or a /profiles/ URL, or add a personal Steam Web API key to resolve this vanity name.",
		problemInvalidID:            "Check the Steam profile URL, SteamID64 or vanity name.",
		problemCountry:              "Leave the Steam Store country blank or enter an assigned two-letter ISO 3166-1 code.",
		problemKey:                  "Steam rejected the Web API key. Check the saved secret in Settings › Extensions › Steam.",
		problemPrivate:              "This Steam profile is private. Make the profile public to see its activity.",
		problemGameDetails:          "Steam did not share these games. Check Game details visibility in Steam.",
		problemAchievements:         "Steam did not share achievement progress. Availability depends on Steam privacy settings and whether the game supports achievements.",
		problemWishlist:             "Steam did not share a wishlist. It may be private, empty or unavailable.",
		problemMissing:              "Steam did not return this item for the selected Store country.",
		problemRateLimited:          "Steam is rate limiting requests. Try again in a moment.",
		problemTimeout:              "Steam took too long to respond. Try again in a moment.",
		problemNetwork:              "Steam is temporarily unavailable. Try again in a moment.",
		problemResponse:             "Steam returned an unexpected response. Try again in a moment.",
		problemCanceled:             "The Steam request was canceled.",
		problemBacklogStore:         "Persona could not access your local Steam backlog.",
		problemWishlistTargetStore:  "Persona could not access your local Steam wishlist target prices.",
		problemRecapStore:           "Persona could not access your local playtime history.",

		problemGlobalAchievements:     "Steam did not share global unlock rates for this game.",
		problemAchievementSchema:      "Steam did not share this game's achievement names and hidden status.",
		problemAchievementDetails:     "Steam did not share complete personal achievement details. Any global rankings are for all players.",
		problemAchievementUnlockTimes: "Steam did not share timestamps for some unlocked achievements.",
		problemGameNews:               "Steam did not share news for this game.",

		problemDiscoveryDisabled: "Steam game research is off (discovery_tools_enabled). You can enable it in Settings › Extensions › Steam.",
		problemDiscoveryTagArgs:  "Use a Steam language code, a tag query of up to 100 characters and a limit from 1 to 50.",
		problemDiscoverySearch:   "Use a valid search sort and language, up to eight tags, supported platforms and a nonnegative regional budget with up to two decimal places.",
		problemDiscoveryDetails:  "Provide one appid or a list of up to %d positive appids, with an optional Steam language code.",
		problemUnknownStoreTag:   "One or more Steam tags could not be resolved. Look up the exact names with steam_store_tags or use numeric tag IDs.",
		problemBuiltInTags:       "Using the built-in list of common Steam tags.",
		problemStoreSearchFailed: "Steam Store search is unavailable and there is no usable cached result for these filters. Try again shortly.",
		problemPartialLibrary:    "Steam returned only part of the library. Ownership is unknown for titles outside that snapshot.",

		problemFriendsDisabled:  "Friends Radar is off by default. Enable it in the Steam extension settings.",
		problemFriendList:       "Steam did not share the friends list. Check Friends List visibility in Steam and the saved Web API key in the extension settings.",
		problemFriendState:      "Steam did not share friend presence in Web API key mode. Check the key and profile visibility in Steam.",
		problemFriendListCap:    "The friends radar checked up to 2,000 friends.",
		problemFriendUnverified: "The visible friends list did not verify one or more selected SteamIDs. Their libraries were skipped.",
		problemFriendName:       "No visible friend has that exact nickname. Check the name or use their SteamID64.",
		problemFriendNameDup:    "More than one visible friend uses that nickname. Select a friend by SteamID64.",
		problemFriendLibrary:    "Steam did not share one or more selected friends' game libraries. Check their Game details visibility. The intersection uses the libraries Steam shared.",
		problemFriendLibraryCap: "The intersection uses up to 20,000 visible games per account. One or more libraries are incomplete.",
		problemCoopStore:        "Some Store categories could not be checked. Games with unknown multiplayer support are included.",
	},
	backlog: backlogText{
		title: "Backlog & local progress", annotation: "Local backlog annotation", status: "Status", statusUnset: "Not set",
		rating: "Personal rating", unrated: "Unrated",
		note: "Next session", tags: "Tags", unmarked: "No local annotation", overlap: "A game can count in more than one category.",
		updatedAt:        "Annotation updated · %s (local)",
		updatedAtUnknown: "Annotation updated · Not recorded (local)",
		notePlaceholder:  "Where did you stop? What’s next? (up to 240 characters)",
		noteDetail:       "Saved locally on this device (up to 240 characters).",
		tagsPlaceholder:  "e.g. solo, co-op, weekend",
		tagsDetail:       "Separate multiple tags with commas or spaces (up to 8 tags, 32 characters each).",
		invalidNote:      "Notes must be valid text of at most 240 characters.",
		invalidTags:      "Use at most 8 tags, each up to 32 characters, separated by commas or spaces.",
		invalidRating:    "Choose a personal rating from 1 to 5 stars, or Unrated.",
		editBtn:          "Edit note & status",
		addBtn:           "Add note & status",
		cancelEdit:       "Cancel",
		save:             "Save annotation", clear: "Clear annotation", confirmClear: "Clear this game's local status, rating, note and tags?",
		saved: "Local Steam annotation saved.", cleared: "Local Steam annotation cleared.",
		accountChanged: "Your Steam account changed. Reopen this game to edit its annotation.",
		activity: map[string]string{
			neverPlayed: "Never played", triedUnder2h: "Tried under 2 hours",
			string(BacklogPlaying): "Playing or recently active", longTerm: "Played 20 hours or more",
		},
		statuses: map[BacklogStatus]string{
			BacklogUnplayed: "Unplayed", BacklogPlaying: "Playing", BacklogQueued: "Queued",
			BacklogPaused: "Paused", BacklogCompleted: "Completed", BacklogDropped: "Dropped",
		},
		pickFamiliar: "You have played it before.", pickRecent: "You played it in the last two weeks.",
		pickTime: "Its recorded playtime fits your time budget.", pickPlaying: "You marked it as playing.",
		pickQueued: "You queued it to play next.", pickPaused: "You marked it as paused.",
		pickUnplayed: "An unopened game from your library.", pickTried: "You have spent under two hours on it.",
		pickLongTerm: "You have spent at least 20 hours on it.", pickCompleted: "You previously marked it as completed.",
		pickRating: "You rated it %d★.", pickTags: "It matches your preferred tags.",
	},
}

var chinese = text{
	storeLanguage: "schinese",
	invalidPage:   "Steam 页面状态无效。", invalidAction: "Steam 页面操作无效。",
	overview: "Steam 概况", status: "玩家状态", refresh: "刷新", back: "返回",
	details: "游戏详情", store: "打开 Steam 商店",
	recent: "最近游玩", recentTime: "近两周", totalTime: "总游玩时长", owned: "拥有游戏",
	library: "游戏库", wishlist: "愿望单", discounted: "愿望单打折",
	search: "搜索游戏库", sort: "游戏库排序",
	byPlaytime: "游玩时长", byLastPlayed: "最近玩过", byName: "名称",
	playStatusAll: "全部", playStatusPlayed: "已玩过", playStatusUnplayed: "吃灰未玩（0 分钟）",
	previous: "上一页", next: "下一页", showing: "第 %d–%d 项，共 %d 项", capped: "此快照包含 %d 款游戏，共 %d 款。",
	noRecent: "近两周没有游玩记录。", noGames: "没有可见的游戏。",
	noMatches: "没有符合搜索条件的游戏。", noFilteredMatches: "没有符合当前搜索和筛选条件的游戏。",
	noPlayedGames: "游戏库里还没有已玩过的游戏。", noUnplayedGames: "游戏库里没有 0 分钟未玩的游戏。",
	lastPlayedRow: "上次游玩 %s", lastPlayedLabel: "上次游玩", lastPlayedSteamDetail: "Steam 官方（UTC）",
	lastPlayedNever: "未玩过", lastPlayedUnknown: "暂无记录",
	missingGame: "当前列表中没有这款游戏。",
	noWishes:    "愿望单为空。", noPrice: "此地区没有挂牌价格。", priceUnchecked: "暂时无法获取价格。", freeToPlay: "免费游玩",
	inGameBadge: "正在游玩", freeBadge: "免费", unpricedBadge: "未定价", pricePendingBadge: "待查价",
	achievements: "成就", noAchievements: "Steam 没有列出这款游戏的成就。", unlocked: "已解锁 %d / %d",
	game: "应用 %d", playing: "游戏中 · %s", unknown: "状态不可用",
	recentNews: "近期官方更新", noRecentNews: "暂未找到近期官方游戏更新。",
	communityHub: "Steam 社区中心",
	aiBadge:      "AI",
	composeHint:  "攻略技能已启用。打开全新 Persona 对话，草稿可编辑。",
	ai: aiText{
		discoveryReady: "调研工具和游戏发现技能已启用。打开全新 Persona 对话，草稿可编辑。",
		libraryReady:   "只从游戏库中选择，不搜索商店。打开全新 Persona 对话，草稿可编辑。",
		connectorOff:   "Steam 连接器已关闭。打开 Steam 扩展设置，在贡献列表中启用。",
		promptOff:      "快捷指令已关闭。打开 Steam 扩展设置，在贡献列表中启用。",
		toolsOff:       "调研工具已关闭。打开 Steam 扩展设置启用工具，再到贡献列表检查游戏发现技能。",
		discoveryOff:   "调研工具已开启，游戏发现技能未开启。打开 Steam 扩展设置，在贡献列表中启用技能。",
		guideOff:       "攻略技能未开启。打开 Steam 扩展设置，在贡献列表中启用技能。",
		unknown:        "无法确认技能状态。打开 Steam 扩展设置，检查贡献列表。",
		publishFailed:  "技能发布失败。打开 Steam 扩展设置，检查扩展状态。",
	},
	tabs: workspaceTabsText{
		overview: "今天",
		library:  "游戏库",
		wishlist: "愿望单",
		store:    "发现",
		topics:   "我的攻略",
		insights: "洞察与复盘",
		settings: "Steam 设置",
	},
	overviewUI: overviewUIText{
		playingCount:      "正在游玩",
		dealsSpotlight:    "值得关注的优惠",
		viewAllWishlist:   "全部愿望单",
		recommend:         "让 AI 发现新游戏",
		nowPlayingSection: "正在游玩",
		continueSection:   "最近在玩",
		focusNoRecent:     "挑选下一款游戏",
		exploreStore:      "发现 Steam 商店",
		exploreStoreHint:  "浏览近期特惠、热销与新品，找到下一款想玩的游戏。",
		tonightLink:       "筛选与换一组",
		updatesLink:       "全部更新",
		updatesPrompt:     "查看常玩游戏的近期官方更新",
		updatesHint:       "官方补丁说明与版本公告。",
		guidesTitle:       "最近攻略",
		progressTitle:     "近期进展",
		addedPlaytime:     "新增游玩",
		addedGames:        "新增 %d 款",
		guideAction:       "攻略",
		discoverSection:   "发现更多",
	},
	libraryFilters: libraryFilterText{
		backlogLabel:     "进度状态",
		backlogAll:       "全部",
		backlogPlaying:   "在玩",
		backlogCompleted: "通关",
		backlogPaused:    "搁置",
		backlogWant:      "想玩",
		backlogUnmarked:  "未标注",
		ratingAll:        "全部评分",
		ratingRated:      "已评",
		rating4Plus:      "4★+",
		tagLabel:         "自定义标签",
		tagAll:           "全部标签",
		applyFilters:     "应用筛选",
		clearFilters:     "重置筛选",
	},
	tonight: tonightText{
		title:          "今晚玩什么",
		subtitle:       "按你的可用时间和心情，从游戏库即时挑选今晚适合开玩的游戏。",
		recommend:      "让 AI 从我的游戏库里挑",
		budgetLabel:    "可用时间",
		budget30m:      "30 分钟",
		budget2h:       "90 分钟",
		budget3h:       "3 小时",
		moodLabel:      "今天想",
		moodContinue:   "继续玩",
		moodBacklog:    "清吃灰",
		moodShort:      "轻松一局",
		moodFresh:      "换换口味",
		picksSection:   "今晚推荐",
		noPicks:        "当前可见游戏库中没有符合此偏好的推荐游戏。",
		shuffleBtn:     "换一组",
		actionsSection: "更多选择",
		batchFooterFmt: "第 %d / %d 组候选",
	},
	coopUI: coopViewText{
		pick: "选择好友", choose: "选择 1–4 位好友", compare: "查看共同游戏", selected: "已选", included: "已对比 %d / %d 位好友的游戏库", skipped: "已跳过 %s · %s", unavailable: "暂时无法读取游戏库", solo: "单人游戏", emptyMode: "本页暂无该模式的游戏。", multiplayer: "多人联机", coop: "合作", localCoop: "本地同屏合作", groupPlayed: "所有人都玩过",
		title:             "共同联机游戏",
		titleWithFriend:   "与 %s 的共同游戏",
		subtitle:          "按共同拥有的游戏对比，联机方式来自 Steam 商店。",
		sharedCount:       "共同拥有",
		coopCount:         "本页支持多人",
		listSection:       "共同游戏",
		combinedTime:      "合计 %s",
		everyonePlayed:    "双方都玩过",
		coopUnknown:       "未分类",
		noSharedGames:     "可见的游戏库中暂无共同游戏。",
		privateLibrary:    "该好友的 Steam 游戏库为私密或暂不可访问。",
		friendsRadarTitle: "好友开黑雷达",
		friendsTapHint:    "点击好友即可查看共同联机游戏。",
		noActiveFriends:   "当前没有在线或正在游玩的好友。",
		moreActiveFriends: "还有其他在线或正在游玩的好友。",
		modeLabel:         "联机方式",
		modeAll:           "全部",
		modeOnlineCoop:    "在线合作",
		modePvP:           "对战",
		modeLocal:         "本地多人",
		lanCoop:           "局域网合作",
	},
	achDetail: achievementDetailText{
		easiestLocked:  "最容易冲的未解锁成就",
		pin:            "钉住冲刺",
		unpin:          "取消钉住",
		pinned:         "已钉住",
		pinLimit:       "每款游戏最多钉住 %d 项成就，请先取消一个目标。",
		sprintTargets:  "冲刺目标与其他未解锁成就",
		recentUnlocked: "近期解锁",
		hiddenTitle:    "隐藏成就",
		hiddenDetail:   "解锁后查看详情",
		unlockedOn:     "解锁于 %s",
		nextSprint:     "最易冲刺",
		perfected:      "全成就达成",
		remainingFmt:   "还差 %d 项",
	},
	sale: saleBudgetText{
		title: "大促预算", amount: "本次预算（%s）", calculate: "计算购买组合", collapse: "收起", changed: "商店币种已变化，请重新输入预算。", invalid: "请输入大于零的预算，最多保留两位小数。", order: "按清单顺序选入",
		total: "合计（%d 款）", left: "剩余预算", saved: "共节省", excluded: "已排除：免费 %d 款 · 无现价 %d 款 · 跨币种 %d 款。", unknown: "另有 %d 款缺少原价，未计入节省额。", empty: "暂无符合预算的在售游戏。",
	},
	wishTarget: wishlistTargetText{
		watchList: "本地价格关注清单", watchAdd: "加入本地价格关注", watchSave: "保存并加入本地关注", watchRemove: "移出本地关注",
		watchOnly: "跟踪价格与折扣变化", watchOff: "在此刷新价格，后台提醒未开启。",
		detailTitle:      "愿望单游戏详情",
		marketOverview:   "价格与商店行情",
		currentPrice:     "当前售价",
		observedLow:      "自记录以来最低价",
		noHistory:        "暂无历史记录",
		regionCurrency:   "商店区域 / 币种",
		viewInStore:      "在 Steam 商店查看",
		comingSoon:       "即将推出",
		unreleasedHint:   "待发售，可提前预设目标价",
		unpriced:         "暂无报价",
		wasPriceDiscount: "原价 %s · 优惠 %d%%",
		sectionTitle:     "目标价提醒",
		description:      "保存目标价后，本页会标出已达标的报价。开启 Steam 收件箱事件后才会在后台检查愿望单。",
		legacyHint:       "当前沿用旧配置中的目标价，保存后将转为本机账号独立管理。",
		priceLabel:       "目标提醒价格（%s）",
		placeholder:      "例如 99 或 19.99",
		inputDetail:      "直接输入 %s 正常金额（正数，最多两位小数）。",
		save:             "保存目标价",
		clear:            "清除目标价",
		confirmClear:     "确认清除这款愿望单游戏的目标价提醒？",
		savedToast:       "已保存目标价（≤ %s）。",
		cleared:          "已清除目标价提醒。",
		invalidPrice:     "请输入有效的正数金额（最多两位小数，例如 99 或 19.99）。",
		accountChanged:   "Steam 账号已切换，请重新打开愿望单详情再修改目标价。",
		currencyChanged:  "商店币种已变更，请重新打开游戏详情，用新币种填写目标价。",
		savedDevice:      "已保存，未监控。目标价仅保存在本机，尚未连接 Steam 账号。",
		savedOnly:        "已保存，未监控。这款游戏不在收件箱检查的愿望单中。",
		unverified:       "已暂停 · 目标价已保存，暂时无法确认愿望单状态。",
		monitoring:       "监控中 · Steam 收件箱更新价格时会检查是否达标。",
		paused:           "已暂停 · 目标价已保存，开启 Steam 收件箱事件后才会监控。",
		rowHint:          "目标价 ≤ %s",
		metBadge:         "已达目标价",
		metBannerTitle:   "已达到目标价",
		metBannerDetail:  "当前 Steam 商店售价已低于或等于你设定的目标价（%s）。",
		editBtn:          "修改目标价",
		setBtn:           "设置目标价",
		reconfirmBtn:     "用 %s 重新确认",
		cancelEdit:       "收起编辑",
		reconfirmBadge:   "需重确认",
		monitoringBadge:  "监控中",
		pausedBadge:      "已暂停",
		savedBadge:       "已保存",
		statusLabel:      "监控状态",
		sideInfoTitle:    "愿望单资料",
		sampleRangeLabel: "记录区间",
	},
	wishRadar: wishlistRadarText{
		sectionTitle:     "促销雷达精选",
		statTotal:        "愿望单总数",
		statDiscounted:   "打折中",
		statTargetMet:    "已达目标价",
		statLocalLow:     "本次新低",
		statFree:         "限时免费 / 免费",
		noDealsHint:      "当前愿望单暂无促销，点击下方任意游戏即可设置目标价持续追踪。",
		localLowBadge:    "本次新低",
		tiedLowBadge:     "持平记录最低价",
		giveawayBadge:    "限时免费",
		filterAll:        "全部",
		filterDiscounted: "打折中",
		filterTargetMet:  "已达目标价",
		filterHasTarget:  "已设目标价",
		emptyDiscounted:  "当前愿望单中没有正在打折的游戏。",
		emptyTargetMet:   "当前愿望单中还没有达到目标价的游戏。",
		emptyHasTarget:   "还没有为愿望单游戏设置目标价，点击任意游戏即可设置。",
	},
	wishHistory: wishlistHistoryText{
		sectionTitle:     "本机价格走势",
		scope:            "仅比较本机在该地区、该币种下记录的报价，不能据此判断 Steam 历史最低价。",
		lowDetail:        "首次出现于 %s · 保留 %d 天样本",
		observedSeries:   "观测价格",
		targetSeries:     "目标价",
		chartDetail:      "观测区间 %s 至 %s（%s）",
		collectingTitle:  "正在本机观测价格",
		collectingDetail: "本机累计记录至少 2 次不同日期的同区报价后，将自动展示价格走势图。",
		targetPrice:      "目标价",
		notSet:           "未设置",
		setTargetHint:    "可在下方设置降价提醒",
		targetMetBelow:   "已达标 · 低于目标 %s",
		targetGap:        "距目标还差 %s",
		currencyMismatch: "已暂停 · 原 %s 目标价需重新确认，请用 %s 重新填写并保存。",
		observations:     "观测样本",
		obsNone:          "暂未记录",
		obsSingle:        "已记录 %s",
		obsRange:         "%s 至 %s",
	},
	recap: recapText{
		title: "游玩复盘", period: "周期", invalidArgs: "请选择 month、quarter、year 或 all，top_n 可设为 1–20。",
		noBaseline: "暂无对比基准。需要本地周期起点快照和至少 24 小时后的可比记录，才能自动累计游玩增量。",
		coverage:   "两次均在库 %d 款（基准 %d 款，当前 %d 款）。新入库游戏的历史时长不计入增量。", noStatus: "吃灰进度暂无对比基准。",
		window: "本地基准 %s，统计至 %s（UTC）。", topGames: "区间内最常玩", addedTime: "新增游玩时长", newGames: "新入库游戏",
		annotations: "当前本机标注", progress: "吃灰消化与进度", backlog: "待消化", movedInto: "%d 款移入", consumption: "吃灰消化率",
		periods: map[recapPeriod]string{recapMonth: "月度", recapQuarter: "季度", recapYear: "年度", recapAll: "全部"},
	},
	insights: insightsText{
		tabRecap:              "游玩复盘",
		tabAchievements:       "成就冲刺",
		tabValue:              "性价比",
		hoursUnit:             "小时",
		trendTitle:            "游戏库累计时长",
		trendSeries:           "累计时长",
		trendFooter:           "%s → %s（UTC）· %d 次快照。总时长受游戏进出库影响，不代表期间新增游玩。",
		topGamesSeries:        "游玩时长",
		backlogConsumedDetail: "已消化 %d / %d 款期初吃灰游戏",
		achTitle:              "成就展示与冲刺",
		achScannedLabel:       "已扫描游戏",
		achCoverage:           "已扫描 %d / 共拥有 %d 款游戏。", achUnknown: "暂时无法确认拥有总数，仅展示已扫描样本。",
		achCandidateDetail:     "最多 %d 款游戏",
		achUnlockedLabel:       "已解锁成就",
		achCompletionDetail:    "已扫样本达成 %.0f%%",
		achPerfectedLabel:      "100% 完美通关",
		achSprintLabel:         "冲刺候选",
		achScopeHint:           "最多统计 12 款游戏，优先查看已钉住的目标，再看近期游玩和总时长最高的游戏。",
		achPartialNotice:       "已读取 %d / %d 款候选游戏的成就进度。",
		perfectedTitle:         "100% 完美通关展示柜",
		perfectedSubtitle:      "全 %d 项成就 · 游玩 %s",
		perfectedEmpty:         "当前扫描的游戏中暂无 100% 全成就游戏。",
		perfectedEmptyDetail:   "在近期游玩或常玩游戏中解锁全部成就后，会自动展示在这里。",
		sprintTitle:            "成就冲刺榜",
		sprintPinned:           "已钉住 %d 项",
		sprintSubtitle:         "已解锁 %d / %d · 还差 %d 项",
		sprintLeftBadge:        "差 %d 项",
		sprintClickHint:        "已钉住的目标排在前面，其次是进度达到 75% 的游戏。点击游戏可调整目标。",
		sprintEmpty:            "暂无冲刺目标。",
		sprintEmptyDetail:      "在游戏详情里钉住未解锁成就，或将成就进度推进到 75%，即可开始冲刺。",
		valueTitle:             "库值与单小时性价比",
		valuePricedLabel:       "已计价付费游戏",
		valueUnpricedDetail:    "未计价 %d · 免费 %d · 跨币种排除 %d。",
		valueKnownTotalLabel:   "已知缓存库值",
		valueRegionDetail:      "%s 区 · %s（本地缓存）",
		valueBestRateLabel:     "最优单小时成本",
		valueRankedLabel:       "上榜游戏",
		valueMinPlaytimeDetail: "已玩 ≥ 1 小时且有标价",
		hydrateValueButton:     "补充常玩游戏价格",
		hydrateValueToast:      "已补充常玩游戏商店价格（当前已缓存 %d 款报价）。",
		valueCacheNote:         "库价值与每小时成本只计入同币种的付费游戏，按已缓存的商店价格估算，不代表实际花费。",
		valueAllCachedNote:     "当前区域下可见游戏库已全部拥有本地缓存报价。",
		valueRankingTitle:      "单小时性价比榜单",
		valueBestBadge:         "最值回票价",
		valueRankingFooter:     "按当前商店缓存价 ÷ 总游玩小时计算（仅统计已玩满 1 小时的付费游戏），点击可查看游戏详情。",
		valueEmptyTitle:        "本地缓存中暂无已玩满 1 小时的计价游戏。",
		valueEmptyDetail:       "点击上方「补充常玩游戏价格」，按需拉取最常玩游戏的商店价格即可生成榜单。",
		achCompletionGauge:     "样本达成率",
		achPerfectedGauge:      "样本全成就占比",
		valueColGame:           "游戏",
		valueColHours:          "时长 (h)",
		valueColPrice:          "参考价",
		valueColRate:           "每小时",
		valueTableCaption:      "按本机缓存商店价估算（%s），点击列标题可排序。",
	},
	memory: memoryText{
		favorites: "Steam 最常玩的游戏包括 %s。", genres: "根据已有商店资料，Steam 常玩的游戏类型包括 %s。",
		topRated: "Steam 个人高分游戏包括 %s。", lowRated: "Steam 个人低分或已搁置的游戏包括 %s。", dropped: "已搁置",
		backlog:     "可见 Steam 游戏库中有 %d 款待玩或暂停、%d 款标注为正在推进、%d 款已通关、%d 款已搁置。",
		annotations: "Steam 本机标注中有 %d 款待玩或暂停、%d 款正在推进、%d 款已通关、%d 款已搁置。",
		playing:     "正在推进 Steam 游戏《%s》。", recent: "近两周玩过 Steam 游戏《%s》。",
		lastPlayed: "上次游玩日期为 %s（UTC）。",
		milestone:  "Steam 游戏《%s》的里程碑（%s）。", completed: "已标注通关", achievements: "已解锁 %d/%d 项成就", hours: "已玩 %d 小时", separator: "、",
	},
	guide: setupGuideText{
		settingsPath: "设置 › 扩展 › Steam",
		openSettings: "前往设置",
		linkProfile:  "打开我的 Steam 个人主页",
		linkAPIKey:   "前往申请 Steam Web API 密钥",
		linkPrivacy:  "打开 Steam 隐私设置",
		zeroSession:  "零会话安全",
		readOnly:     "仅只读",
		actionNeeded: "需要调整",
		privateBadge: "私密",
		keyRejected:  "密钥无效",
		invalidID:    "格式有误",
		important:    "重要提醒",
		publicBadge:  "设为公开",
		uncheckBadge: "取消勾选",

		introSection:      "零会话接入指引",
		introTitle:        "连接你的 Steam 账号",
		introSubtitle:     "Persona 采用零会话只读访问 —— 服务端不登录 Steam 账号、不保存登录令牌，彻底避免异地登录触发安全告警（红信）。",
		tierNoKeyLabel:    "免密钥可用",
		tierNoKeyValue:    "愿望单、目标价提醒与商店游戏调研",
		tierWithKeyLabel:  "补充 API 密钥",
		tierWithKeyValue:  "个人资料、游戏库、游玩时长、成就与好友雷达",
		step1Section:      "第 1 步 · 获取你的 SteamID",
		step1Title:        "粘贴 Steam 个人主页链接或填写 SteamID64",
		step1Detail:       "支持直接粘贴完整 Steam 主页链接（例如 https://steamcommunity.com/profiles/7656119.../ 或 https://steamcommunity.com/id/yourname/），也可直接填写 17 位 SteamID64 或自定义 ID。",
		step2Section:      "第 2 步 · 申请个人只读 Web API 密钥（可选）",
		step2PublicBadge:  "免密钥",
		step2PublicTitle:  "仅填 SteamID64 即可立即可用愿望单与商店调研",
		step2PublicDetail: "仅填写 17 位 SteamID64（或 /profiles/... 链接），无需 API 密钥即可立即使用愿望单、目标价提醒与商店游戏调研。",
		step2KeyBadge:     "解锁全功能",
		step2KeyTitle:     "解锁游戏库、游玩时长、成就与好友雷达",
		step2KeyDetail:    "在 Steam 申请个人只读 Web API 密钥可解锁个人资料、拥有游戏库、近期游玩、游玩复盘、成就与好友开黑雷达。域名栏填 localhost 等任意标识即可；需非受限 Steam 账号（累计消费满 5 美元）；仅用于只读查询，不会产生 Steam 登录会话。",
		step3Section:      "第 3 步 · 将 Steam 隐私设为公开",
		step3PublicTitle:  "将「我的个人资料」与「游戏详情」设为公开",
		step3PublicDetail: "Steam Web API 仅读取你公开的数据；若后续开启「好友开黑雷达」，也请将「好友列表」设为公开。",
		step3PlayTitle:    "务必取消勾选隐藏总游玩时间",
		step3PlayDetail:   "请务必取消勾选「即使在我公开游戏详情时，仍将我的总游戏时间设为私密」，否则 Steam 返回的游玩时长将为空或 0。",
		step4Section:      "第 4 步 · 在设置中保存并刷新",
		step4Title:        "前往「设置 › 扩展 › Steam」填写并保存",
		step4Detail:       "打开「设置 › 扩展 › Steam」，粘贴 Steam 个人主页链接或 SteamID64（以及可选的 Web API 密钥）并保存，然后回到本页点击「刷新」。",

		publicTitle:        "公开只读模式 · 愿望单与商店调研已就绪",
		publicSubtitle:     "当前使用零会话公开只读访问 —— 愿望单、目标价提醒与商店调研无需 API 密钥即可使用。",
		publicActiveBadge:  "愿望单已就绪",
		publicUnlockTitle:  "补充个人只读密钥，解锁完整游戏库与时长",
		publicUnlockDetail: "在「设置 › 扩展 › Steam」补充个人只读 Web API 密钥（申请时域名填 localhost 即可），即可解锁个人资料、拥有游戏库、近期游玩、游玩复盘、成就与好友雷达。同时请在 Steam 公开「我的个人资料」与「游戏详情」，并取消勾选「即使在我公开游戏详情时，仍将我的总游戏时间设为私密」。",

		vanityTitle:     "自定义主页链接需要 Web API 密钥",
		vanitySubtitle:  "Steam 需要 Web API 密钥才能解析自定义 /id/ 链接或自定义名称。请在「设置 › 扩展 › Steam」任选以下一种方式：",
		vanityOptABadge: "方案 A · 免密钥",
		vanityOptATitle: "改用 17 位 SteamID64 或 /profiles/ 链接",
		vanityOptADesc:  "打开你的 Steam 主页复制 17 位 SteamID64 或 /profiles/... 链接，无需 API 密钥即可立即使用愿望单与商店调研。",
		vanityOptBBadge: "方案 B · 全功能",
		vanityOptBTitle: "补充个人只读 Web API 密钥",
		vanityOptBDesc:  "申请个人只读 Web API 密钥（域名填 localhost 即可），自动解析自定义主页链接并解锁个人资料、游戏库、游玩时长、成就与好友雷达。",

		privacySectionTitle:    "检查 Steam 隐私设置",
		privacyProfileTitle:    "我的个人资料 → 公开",
		privacyProfileDetail:   "公开后 Persona 才能读取你的 Steam 资料、在线状态与愿望单。",
		privacyGamesTitle:      "游戏详情 → 公开",
		privacyGamesDetail:     "公开后才可读取拥有游戏库、近期游玩、愿望单与成就进度。",
		privacyPlaytimeTitle:   "务必取消勾选隐藏总游玩时间",
		privacyPlaytimeDetail:  "请务必取消勾选「即使在我公开游戏详情时，仍将我的总游戏时间设为私密」，否则游玩时长将显示为空或 0。",
		gameDetailsCompactHint: "请在 Steam 将「游戏详情」设为公开，并务必取消勾选「即使在我公开游戏详情时，仍将我的总游戏时间设为私密」。",

		keyTitle:          "Steam 拒绝了当前 Web API 密钥",
		keySubtitle:       "Steam 未接受已保存的 Web API 密钥。请核对或重新生成个人密钥，并在「设置 › 扩展 › Steam」更新保存。",
		keyCheckTitle:     "核对或重新生成个人密钥",
		keyCheckDetail:    "请确认完整复制了密钥、无多余空格，且未在 Steam 后台吊销。若只需公开愿望单与商店调研，也可清空密钥并填写 17 位 SteamID64。",
		keySettingsTitle:  "前往「设置 › 扩展 › Steam」更新",
		keySettingsDetail: "更新并保存「个人 Steam Web API 密钥（可选）」，然后回到本页点击「刷新」。",

		invalidIDTitle:          "请检查 Steam 主页链接或 SteamID",
		invalidIDSubtitle:       "Persona 无法识别或找到该 Steam 账号。请打开你的 Steam 个人主页复制完整链接，然后在「设置 › 扩展 › Steam」更新保存。",
		invalidIDFormatsTitle:   "支持的格式",
		invalidIDFormatsDetail:  "https://steamcommunity.com/profiles/7656119.../ · https://steamcommunity.com/id/yourname/ · 17 位 SteamID64 · 自定义名称（需配合 Web API 密钥）。",
		invalidIDSettingsTitle:  "前往「设置 › 扩展 › Steam」修改",
		invalidIDSettingsDetail: "重新粘贴有效的 Steam 主页链接或 17 位 SteamID64 并保存，然后回到本页点击「刷新」。",

		cardSetupTitle:      "连接 Steam",
		cardSetupDetail:     "零会话只读配置 · 点击查看接入引导",
		cardSetupBadge:      "待配置",
		cardPublicFooter:    "公开只读模式 · 愿望单已就绪；在「设置 › 扩展 › Steam」补充 Web API 密钥可解锁完整游戏库。",
		cardPrivateFooter:   "资料为私密 · 请在 Steam 公开个人资料与游戏详情，并取消勾选隐藏总游玩时间。",
		cardVanityTitle:     "自定义链接需 API 密钥",
		cardVanityDetail:    "改填 17 位 SteamID64 或在设置中补充 Web API 密钥。",
		cardVanityBadge:     "需调整",
		cardKeyTitle:        "Web API 密钥无效",
		cardKeyDetail:       "请在「设置 › 扩展 › Steam」核对或重新生成密钥。",
		cardKeyBadge:        "密钥异常",
		cardInvalidIDTitle:  "SteamID 或链接无效",
		cardInvalidIDDetail: "请在设置中核对 Steam 主页链接或 17 位 SteamID64。",
		cardInvalidIDBadge:  "需核对",
		cardCountryTitle:    "商店区域设置无效",
		cardCountryDetail:   "请在设置中选择自动识别或有效的两位国家代码。",
		cardCountryBadge:    "需核对",
	},
	storeUI: publicStoreText{
		connectSection:       "公开商店模式",
		connectTitle:         "免账号浏览 Steam 商店",
		connectToday:         "现在就可以查看本地攻略或练习雀魂。添加 Steam 个人主页和 Web API 密钥后，这里会显示最近玩过的游戏。",
		connectLibrary:       "无需配置账号即可查看本地攻略。要查看已拥有的游戏，请添加 Steam 个人主页和 Web API 密钥，并公开游戏详情。",
		connectSubtitle:      "当前处于零账号公开商店模式 —— 无需登录 Steam、零风控风险。前往「设置 › 扩展 › Steam」粘贴个人主页链接或 SteamID64（及可选只读 Web API 密钥），即可解锁愿望单、游戏库、游玩时长与成就。",
		publicStoreBadge:     "公开商店",
		setupSteps:           "查看获取步骤",
		searchPlaceholder:    "搜索 Steam 商店游戏",
		recommend:            "让 AI 在商店找新游戏",
		searchSection:        "商店搜索结果",
		searchSectionQuery:   "搜索 · %s",
		filteredSectionTitle: "商店发现 · %s",
		noSearchResults:      "未找到匹配的 Steam 商店游戏。",
		noFilterResults:      "没有符合当前筛选条件的 Steam 商店游戏。",
		clearSearch:          "清除搜索",
		resetFilters:         "重置筛选",
		searchUnavailable:    "Steam 商店搜索暂不可用。",
		specialsSection:      "精选特惠",
		topSellersSection:    "热销商品",
		comingSoonSection:    "即将推出",
		newReleasesSection:   "新品发布",
		freeSection:          "免费与喜加一",
		highlightsSection:    "公开商店精选",
		highlightsEmpty:      "Steam 商店精选暂不可用，你仍可在上方搜索游戏或点击刷新重试。",
		categoryEmpty:        "当前分栏暂无可展示的 Steam 商店游戏。",
		retry:                "重试",
		catSpecials:          "特惠",
		catTopSellers:        "热销",
		catComingSoon:        "即将推出",
		catNewReleases:       "新品",
		catFree:              "免费喜加一",
		platformAll:          "全部平台",
		platformDeck:         "Steam Deck",
		tagAll:               "全部标签",
		tagCoop:              "合作",
		tagRoguelike:         "肉鸽",
		tagRPG:               "RPG",
		tagIndie:             "独立",
		eventsSection:        "Steam 官方大促与新品节",
		eventsFooter:         "依据 Steam 官方公布的大促与新品节日程计算（UTC）。",
		eventActiveOne:       "进行中 · 剩 1 天",
		eventActiveMany:      "进行中 · 剩 %d 天",
		eventUpcomingOne:     "1 天后开始",
		eventUpcomingMany:    "%d 天后开始",
		eventSpringSale:      "Steam %s 春季特卖",
		eventSummerSale:      "Steam %s 夏季特卖",
		eventAutumnSale:      "Steam %s 秋季特卖",
		eventWinterSale:      "Steam %s 冬季特卖",
		eventNextFest:        "Steam 新品节 · %s 年 %s",
		eventFallbackSale:    "Steam 官方活动",
		detailTitle:          "商店游戏详情",
		openStorePageBtn:     "查看 Steam 商店页",
		aboutSection:         "关于这款游戏",
		showFullAbout:        "展开完整介绍",
		collapseAbout:        "收起介绍",
		screenshotsSection:   "游戏截图",
		screenshotLabel:      "截图 %d",
		reviewsLabel:         "玩家评测",
		reviewsCountOne:      "1 篇评测",
		reviewsCountMany:     "%s 篇评测",
		noReviews:            "暂无评测",
		deckLabel:            "Steam Deck",
		deckVerified:         "已验证",
		deckPlayable:         "可玩",
		deckUnsupported:      "不支持",
		deckUnknown:          "未知",
		compareRegionsBtn:    "对比多区价格（CN / HK / JP / US）",
		hideRegionsBtn:       "收起多区比价",
		regionalSection:      "多区价格对比",
		regionalTableCaption: "各主要区域 Steam 商店实时报价对比。",
		regionalPartialNote:  "部分区域报价来自缓存或暂不可用。",
		colRegion:            "地区",
		colFinalPrice:        "现价",
		colOriginalPrice:     "原价",
		colDiscount:          "折扣",
		regionNames: map[string]string{
			"CN": "中国大陆 (CN)",
			"HK": "中国香港 (HK)",
			"JP": "日本 (JP)",
			"US": "美国 (US)",
		},
		metadataSection:           "游戏信息",
		developers:                "开发商",
		publishers:                "发行商",
		genres:                    "类型",
		features:                  "支持特性",
		languages:                 "支持语言",
		dlcLabel:                  "DLC 扩展内容",
		dlcCountOne:               "1 个 DLC",
		dlcCountMany:              "共 %d 个 DLC",
		dlcHint:                   "可在 Steam 商店页查看全部扩展包与 DLC",
		featSinglePlayer:          "单人",
		featMultiplayer:           "多人",
		featOnlineCoop:            "在线合作",
		featLocalCoop:             "本地合作",
		featCoop:                  "合作",
		featControllerFull:        "完全支持控制器",
		featControllerPartial:     "部分支持控制器",
		featAchievements:          "Steam 成就",
		featCloud:                 "Steam 云",
		featWorkshop:              "Steam 创意工坊",
		featTradingCards:          "Steam 集换式卡牌",
		pcReqSection:              "PC 系统配置要求",
		pcReqMinimum:              "最低配置",
		pcReqRecommended:          "推荐配置",
		releaseDate:               "发售日期",
		platforms:                 "支持平台",
		targetDesc:                "仅保存在本机，无需连接 Steam 账号；若当前商店售价已达到目标价，将在此立即高亮提示。",
		accountTargetDesc:         "保存在你当前 Steam 账号的本机目标价中；若当前商店售价已达到目标价，将在此立即高亮提示。",
		confirmClearTarget:        "确认清除这款游戏的本机目标价监控？",
		detailFallbackNote:        "当前显示基础商店信息，可前往 Steam 官方商店页查看完整详情。",
		inLibraryBadge:            "已在库中",
		onWishlistBadge:           "已在愿望单",
		ownershipOwnedNote:        "这款游戏已在你的 Steam 游戏库中。",
		ownershipWishlistNote:     "这款游戏已在你的 Steam 愿望单中。",
		tabOverview:               "概览",
		tabAbout:                  "简介与配置",
		tabMedia:                  "截图",
		reviewsPosNegFmt:          "%s 好评 · %s 差评",
		regionalLocalCurrencyNote: "各区报价均以当地币种展示，不跨币种直接比较或折算。",
		regionalSortedNote:        "已按 %s 报价从低到高排序。",
	},
	storage: storageText{
		title:            "存储与缓存",
		subtitle:         "必要数据受保护，清理缓存不会删除；可重建快照与封面图片会自动控制在缓存上限内。",
		totalLocal:       "总本地占用",
		essentialData:    "必要数据",
		protectedDetail:  "受保护",
		cacheUsed:        "缓存已用",
		cacheUsageLabel:  "缓存上限",
		ofLimitFmt:       "上限 %s（%s）",
		clearCache:       "清理缓存",
		confirmClear:     "清理可重建的 Steam 快照与图片缓存？你的评分、备注、目标价与历史记录都会完整保留。",
		clearedNotice:    "已清理可重建缓存，必要数据已完整保留。",
		clearFailed:      "暂时无法清理 Steam 缓存。",
		adjustLimit:      "调整缓存上限",
		essentialSection: "必要数据",
		essentialFooter:  "这些受保护的本机文件保存你的个人评分、备注、愿望单目标价与历史记录，清理缓存或达到缓存上限时绝不会被删除。",
		cacheSection:     "缓存数据",
		cacheFooter:      "Steam 会优先展示已缓存的快照并在后台自动刷新；当缓存超出配置的上限时，会自动淘汰最久未使用的文件。",
		entryOne:         "%d 条",
		entryMany:        "%d 条",
		fileOne:          "%d 个文件",
		fileMany:         "%d 个文件",
		essentialGroups: map[string]storageGroupText{
			"backlog":          {title: "游戏状态、评分与备注", subtitle: "本机游玩进度、个人评分、备注与标签"},
			"wishlist_targets": {title: "愿望单目标价", subtitle: "每款游戏的本机降价目标提醒"},
			"inbox":            {title: "收件箱提醒状态", subtitle: "已提醒记录与每日提醒上限"},
			"history":          {title: "价格与游玩历史", subtitle: "本机观测最低价与游玩复盘基线"},
			"topics":           {title: "游戏专题", subtitle: "本机攻略、速查 Wiki 与练习题进度"},
		},
		cacheGroups: map[string]storageGroupText{
			imageCacheDir:      {title: "封面与头像图片", subtitle: "本地缓存的游戏封面与玩家头像"},
			artworkCacheGroup:  {title: "官方封面路径索引", subtitle: "官方游戏封面图片索引"},
			accountCacheGroup:  {title: "账号、游戏库与最近游玩", subtitle: "个人资料、拥有游戏库与近期游玩快照"},
			wishlistCacheGroup: {title: "愿望单与价格快照", subtitle: "愿望单条目与区域商店报价快照"},
			gameCacheGroup:     {title: "成就与官方更新", subtitle: "成就架构、达成率与官方更新公告"},
			publicCacheGroup:   {title: "公开商店浏览与搜索", subtitle: "精选特惠、热销榜单、搜索与商店详情"},
			friendsCacheGroup:  {title: "好友开黑雷达", subtitle: "可选开启的好友名单与在线状态快照"},
		},
	},
	topics: topicsText{
		hubTitle:                "游戏专题",
		hubSubtitle:             "选择游戏查看已保存的攻略、速查表与决策练习。",
		localBadge:              "已保存",
		featuredSection:         "精选与已建游戏专题",
		libraryGallerySection:   "来自你的 Steam 游戏库",
		customSection:           "为其他游戏创建攻略",
		readyBadge:              "攻略已就绪",
		pin:                     "固定攻略",
		unpin:                   "取消固定",
		pinned:                  "已固定",
		resumeFmt:               "续读：%s",
		featuredBadge:           "精选",
		mahjongTableBadge:       "牌桌练习台",
		mahjongFeaturedSubtitle: "14 张日麻牌效练习与何切手牌分析",
		featuredEnterHint:       "进入游戏专题 · 可一键生成攻略",
		libraryTilePlaytimeFmt:  "总游玩 %s",
		storeUnavailable:        "暂时无法读取已保存的游戏专题。",
		countsFmt:               "%d 章节 · %d 速查表 · %d 练习题",
		updatedOn:               "更新于 %s",
		appIDLabel:              "Steam 商店链接或游戏编号",
		appIDPlaceholder:        "例如 2868840",
		appIDDetail:             "粘贴 Steam 商店游戏链接，或输入游戏编号。",
		gameNameLabel:           "游戏名称（可选）",
		gameNamePlaceholder:     "例如 杀戮尖塔 2",
		buildCustomBtn:          "用 AI 生成攻略",
		composeFooter:           "",
		invalidAppID:            "请输入有效的 Steam 商店 /app/<id> 链接或游戏编号。",
		contextSaveFailed:       "暂时无法准备该游戏的攻略请求。",

		gameHubTitle:             "游戏专题",
		gameInfoTitle:            "游戏资料",
		inLibraryBadge:           "已在库中",
		noGuideStatus:            "暂未建立攻略",
		playtimeLabel:            "总游玩",
		recentPlaytimeLabel:      "近两周",
		guideContentsLabel:       "攻略内容",
		openTopicBtn:             "打开专题",
		openGameHubBtn:           "进入游戏专题页",
		openMahjongHubBtn:        "进入雀魂牌桌与专题",
		buildTopicBtn:            "用 AI 生成专属攻略",
		refreshWithAI:            "用 AI 修订攻略",
		playtimeBadgeFmt:         "已玩 %s",
		landingSubtitle:          "暂未建立攻略",
		landingGuideHint:         "一键在新对话中生成专属攻略、速查表与决策练习，或先查看商店与游玩记录。",
		mahjongLandingSubtitle:   "立直麻将牌效练习与何切分析工作台",
		landingActionsTitle:      "开始使用",
		landingStoreDetail:       "查看价格、评价、截图与跨区报价。",
		landingPlaytimeTitle:     "查看游玩记录与成就",
		landingPlaytimeDetailFmt: "已在你的游戏库中 · 总游玩 %s",

		mahjongShowcaseTitle:        "上桌练习与分析",
		mahjongPracticeSection:      "我的练习",
		mahjongGuideSection:         "攻略与更多",
		mahjongWebEnterTableBtn:     "进入 2.5D 雀魂牌桌",
		mahjongWebStandardTitle:     "标准视图：何切分析与练习",
		mahjongWebStandardSubtitle:  "输入自定义 14 张手牌分析进张，并记录历史战绩",
		mahjongNativeTrainerBtn:     "开始牌效练习",
		mahjongNativeAnalyzerTitle:  "何切手牌分析",
		mahjongNativeAnalyzerDetail: "评估任意 14 张手牌，对比最优切与有效进张",
		mahjongBestStreakFmt:        "最高 %d 连胜",

		modeSections: "章节",
		modeTables:   "速查表",
		modeDrills:   "决策练习",
		modeSources:  "来源",

		patchStaleBadge: "AI 修订攻略",
		patchStaleTitle: "游戏更新晚于攻略",

		sectionsListTitle: "章节目录",
		activeSection:     "阅读中",
		noSections:        "该专题尚未保存任何攻略章节。",
		sectionKinds: map[string]string{
			"overview":     "总览",
			"builds":       "构筑",
			"tips":         "技巧",
			"achievements": "成就",
			"custom":       "攻略",
		},

		wikiSearchLabel:       "关键词搜索",
		wikiSearchBtn:         "搜索",
		wikiSearchPlaceholder: "按关键词搜索速查表",
		wikiQueryBannerFmt:    "已按关键词 %q 过滤速查表",
		wikiClearSearch:       "清除搜索",
		noTables:              "该专题尚未保存任何速查 Wiki 表。",
		noTableMatches:        "没有匹配 %q 的速查表内容。",
		tableTruncatedFmt:     "当前展示 %d/%d 列、%d/%d 行，可使用关键词搜索缩小范围。",
		tableTagsFmt:          "标签：%s",

		noDrills:           "该专题尚未保存任何决策练习题。",
		drillQuestionLabel: "当前题号",
		drillAttemptsLabel: "累计作答",
		drillAccuracyLabel: "总正确率",
		drillPerItemFmt:    "本题战绩：%d/%d 正确",
		drillDifficultyFmt: "难度：%s",
		drillCorrectBadge:  "正解",
		drillYourPickBadge: "你的选择",
		drillCorrectTitle:  "回答正确！",
		drillWrongTitle:    "回答有误 — 最佳选项为 %s。",
		drillCorrectToast:  "回答正确，已记录练习成绩。",
		drillWrongToast:    "已记录本次作答，可查看下方解析。",
		drillPrevBtn:       "上一题",
		drillNextBtn:       "下一题",
		drillsListTitle:    "全部练习题",
		drillActiveBadge:   "当前",
		drillAttemptFailed: "暂时无法记录练习作答。",

		sourcesTitle:       "参考来源",
		noSources:          "该专题尚未记录外部参考来源。",
		manageTitle:        "专题信息与管理",
		metaAppID:          "Steam AppID",
		metaUpdated:        "最后更新",
		metaSyncedNews:     "已同步官方更新",
		metaTags:           "标签",
		metaModules:        "启用模块",
		openGameDetailBtn:  "打开游戏详情",
		deleteTopicBtn:     "删除专题",
		confirmDeleteTopic: "确定要删除这个本地保存的游戏专题（含攻略章节、速查表与练习记录）吗？",
		deletedToast:       "已删除该游戏专题。",
		deleteFailed:       "暂时无法删除该游戏专题。",
	},
	mahjong: mahjongText{
		hubStatsFmt: "%d 题 · %.0f%% 命中",

		pageTitle:    "日麻牌效练习台",
		pageSubtitle: "雀魂 / 立直麻将本地向听与有效进张计算器，支持牌效练习与何切手牌分析。",
		modeTrainer:  "牌效练习",
		modeAnalyzer: "何切分析",

		statAttempts:        "累计题数",
		statHitRate:         "最优切命中率",
		statStreak:          "当前连胜",
		statBestStreak:      "最高连胜",
		statShanten:         "当前向听",
		statBestDiscard:     "最优切",
		statBestUkeire:      "有效进张",
		statVisibleDeducted: "已扣可见牌",

		handSectionTitle:   "当前 14 张手牌",
		mpszCodeLabel:      "MPSZ 牌谱",
		tiles14Badge:       "14 张",
		tiles13Badge:       "13 张",
		suitMan:            "万子 (m)",
		suitPin:            "筒子 (p)",
		suitSou:            "索子 (s)",
		suitHonors:         "字牌 (z)",
		shantenAgari:       "和牌（已完成牌型）",
		shantenAgariShort:  "和牌",
		shantenTenpai:      "听牌（0 向听）",
		shantenTenpaiShort: "听牌",
		shanten1:           "一向听",
		shanten2:           "两向听",
		shanten3:           "三向听",
		nShantenFmt:        "%d 向听",

		pickDiscardTitle:      "选择你的切牌",
		pickDiscardFooter:     "选择牌效最优的切牌（优先降低向听数，其次最大化有效进张枚数）。",
		discardChoiceFmt:      "切 %s",
		discardChoiceMultiFmt: "切 %s（×%d）",

		resultSectionTitle:       "何切点评与精确进张排行",
		bestBadge:                "最优切",
		suboptimalBadge:          "非最优",
		feedbackOptimalTitle:     "最优切：%s",
		feedbackOptimalDetail:    "%s · %d 枚有效进张（%d 种）",
		feedbackSuboptimalTitle:  "你切了 %s — 最优切：%s",
		feedbackSuboptimalDetail: "你的选择：%s（%d 枚有效进张）· 最优切：%s（%d 枚有效进张）",
		optimalToast:             "命中最优切！连胜已更新。",
		suboptimalToast:          "已记录作答，可对比下方精确进张排行。",
		recordFailed:             "暂时无法保存日麻练习战绩。",
		yourPickTag:              "你的选择",

		colDiscard:             "切牌",
		colShanten:             "向听数",
		colUkeire:              "有效进张",
		colUkeireTiles:         "进张牌",
		colRemaining:           "剩余枚数",
		ukeireCountFmt:         "%d 枚 (%d 种)",
		analyzerTableCaption:   "★ 表示最优切，按向听数、有效进张枚数与进张种数排序。",
		analyzerVisibleCaption: "★ 表示最优切 · 已扣除 %d 张场况可见牌。",

		nextHandBtn:      "下一题",
		analyzeInWWYDBtn: "在何切分析器中打开",
		askAIBtn:         "请 AI 点评这手牌",
		reviewRequires14: "请 AI 战术点评需要有效的 14 张 MPSZ 手牌。",

		missedSectionTitle:   "错题回顾",
		missedRowSubtitleFmt: "%s · 点击在练习台重练",
		retryLabel:           "重练",

		analyzerFormTitle:       "自定义 MPSZ 何切分析器",
		handInputLabel:          "手牌（13 或 14 张 MPSZ）",
		handInputPlaceholder:    "例如 12345m234p6789s55z（0m/0p/0s 表示赤五）",
		handInputDetail:         "花色：m=万、p=筒、s=索、z=字牌(1–7z)，支持赤宝牌 0m/0p/0s。",
		visibleInputLabel:       "场况可见牌（可选）",
		visibleInputPlaceholder: "例如 33m666m（舍牌、副露、宝牌指示牌）",
		visibleInputDetail:      "从剩余有效进张枚数中扣除场上已现牌。",
		analyzeBtn:              "开始何切分析",
		clearBtn:                "清空",
		analyzerEmptyTitle:      "输入手牌或选用经典牌型",
		analyzerEmptyDetail:     "在上方输入任意 13 或 14 张 MPSZ 手牌，或点击下方经典何切示例，立即本地计算向听与进张。",
		analyzerResultTitle:     "分析结果",
		visibleDeductedNote:     "已从剩余有效进张中扣除 %d 张场况可见牌（%s）。",
		hand13Note:              "当前为 13 张手牌：已计算精确向听数与有效进张。补入第 14 张摸牌后可查看完整何切排行并请 AI 点评。",
		invalidInputBadge:       "格式无效",
		invalidInputTitle:       "无法解析输入的牌谱",
		invalidInputDetailFmt:   "请检查 MPSZ 手牌或可见牌格式：%s",

		presetsTitle:       "经典何切示例",
		presetBtnFmt:       "%s — %s",
		presetShapeTitle:   "一向听复合牌型",
		presetChiitoiTitle: "七对与面子手抉择（含赤五）",
		presetKokushiTitle: "国士无双",
	},
	inboxPrice: "愿望单价格提醒", inboxGiveaway: "喜加一", inboxRelease: "Steam 已发售", inboxDemo: "免费试玩已开放",
	inboxRoundup: "愿望单大促精选", inboxGiveawayHint: "前往 Steam 商店页面查看并领取限时免费优惠。",
	inboxReleaseHint: "这款愿望单游戏已发售，可前往 Steam 商店查看。", inboxDemoHint: "前往 Steam 商店页面下载免费试玩。",
	inboxThreshold: "折扣达到 %d%%", inboxTarget: "已达到目标价", inboxNewLow: "本机观测新低",
	inboxUnits: "%d Steam 价格单位（%s）", inboxTop: "%d 款愿望单游戏在 %s 区打折，精选 %d 款。",
	minutes: "%d 分钟", hoursMinutes: "%d 小时 %d 分钟", discount: "优惠 %d%%", atLeast: "%d+", stale: "当前显示缓存数据。",
	friendsPlaying: "好友在玩", noFriendsPlaying: "当前没有好友公开显示正在游玩。",
	moreFriendsPlaying: "还有其他好友正在游玩。", unknownFriend: "Steam 好友",
	invalidFriendSelection: "请用单个 17 位 SteamID64 或完整昵称指定好友，也可提供 1–5 个不重复的 SteamID64。",
	statusViaUnconfigured:  "公开商店调研（未配置账号）",
	statusViaPublic:        "公开只读（无登录会话 · 愿望单与调研）",
	statusViaWebAPIKey:     "Web API 密钥（只读 · 无登录会话）",
	states: map[string]string{
		"offline": "离线", "online": "在线", "busy": "忙碌", "away": "离开",
		"snooze": "暂离", "looking_to_trade": "想交易", "looking_to_play": "想玩游戏", "invisible": "隐身",
	},
	problems: map[problem]string{
		problemSetup:                "请在「设置 › 扩展 › Steam」填写 Steam 个人主页链接或 SteamID64。",
		problemKeyRequired:          "请在「设置 › 扩展 › Steam」添加个人 Steam Web API 密钥，以读取个人资料、游戏库、近期游玩、成就和好友。",
		problemKeyRequiredForVanity: "请填写 17 位 SteamID64 或 /profiles/ 主页链接，或添加个人 Steam Web API 密钥以解析自定义名称。",
		problemInvalidID:            "请检查 Steam 个人主页链接、SteamID64 或自定义名称。",
		problemCountry:              "请留空以自动识别 Steam 商店区域，或填写有效的两位 ISO 3166-1 国家代码。",
		problemKey:                  "Steam 拒绝了 Web API 密钥，请在「设置 › 扩展 › Steam」检查已保存的密钥。",
		problemPrivate:              "此 Steam 个人资料为私密状态。公开资料后可查看游戏活动。",
		problemGameDetails:          "Steam 未共享这些游戏。请检查 Steam 中「游戏详情」的可见性。",
		problemAchievements:         "Steam 未共享成就进度。可见范围取决于 Steam 隐私设置及游戏是否支持成就。",
		problemWishlist:             "Steam 未共享愿望单。愿望单可能为私密、为空或暂不可访问。",
		problemMissing:              "Steam 未返回所选商店地区的此项目。",
		problemRateLimited:          "Steam 正在限制请求频率，请稍后重试。",
		problemTimeout:              "Steam 响应超时，请稍后重试。",
		problemNetwork:              "Steam 暂时不可用，请稍后重试。",
		problemResponse:             "Steam 返回了无法识别的数据，请稍后重试。",
		problemCanceled:             "Steam 请求已取消。",
		problemBacklogStore:         "Persona 无法访问本机 Steam 游戏标注。",
		problemWishlistTargetStore:  "Persona 无法访问本机 Steam 愿望单目标价。",
		problemRecapStore:           "Persona 无法访问本机 Steam 游玩历史。",

		problemGlobalAchievements:     "Steam 未共享这款游戏的全球成就达成率。",
		problemAchievementSchema:      "Steam 未共享这款游戏的成就名称和隐藏状态。",
		problemAchievementDetails:     "Steam 未共享完整的个人成就明细。全球榜单适用于所有玩家。",
		problemAchievementUnlockTimes: "Steam 未共享部分已解锁成就的解锁时间。",
		problemGameNews:               "Steam 未共享这款游戏的更新消息。",

		problemDiscoveryDisabled: "Steam 游戏调研已关闭（discovery_tools_enabled）。可在「设置 › 扩展 › Steam」开启。",
		problemDiscoveryTagArgs:  "请使用 Steam 语言代码，输入最多 100 字的标签关键词，并将返回上限设为 1–50。",
		problemDiscoverySearch:   "请使用有效的排序、语言和平台，提供最多 8 个标签，以及最多两位小数的非负地区预算。",
		problemDiscoveryDetails:  "请提供一个 appid，或最多 %d 个正整数 appids，可选填 Steam 语言代码。",
		problemUnknownStoreTag:   "无法识别一个或多个 Steam 标签。请用 steam_store_tags 查询准确名称，或直接提供标签 ID。",
		problemBuiltInTags:       "当前使用内置的 Steam 常用标签。",
		problemStoreSearchFailed: "Steam 商店搜索暂不可用，且这组筛选条件没有可用的缓存结果。请稍后重试。",
		problemPartialLibrary:    "Steam 只返回了部分游戏库，无法确认快照以外游戏的拥有状态。",

		problemFriendsDisabled:  "好友开黑雷达默认关闭，请在 Steam 扩展设置中开启。",
		problemFriendList:       "Steam 未共享好友列表。请检查 Steam 的好友列表隐私设置和扩展的 Web API 密钥。",
		problemFriendState:      "Steam 未通过 Web API 密钥模式共享好友状态。请检查密钥和 Steam 资料的可见性。",
		problemFriendListCap:    "好友开黑雷达最多检查 2,000 位好友。",
		problemFriendUnverified: "可见的好友列表无法确认部分所选 SteamID 的好友身份，已跳过其游戏库。",
		problemFriendName:       "可见好友中没有完全匹配的昵称。请检查昵称，或使用好友的 SteamID64。",
		problemFriendNameDup:    "多位可见好友使用相同的昵称，请使用 SteamID64 指定好友。",
		problemFriendLibrary:    "Steam 未共享部分所选好友的游戏库。请检查对方的「游戏详情」可见性。交集使用 Steam 已共享的游戏库。",
		problemFriendLibraryCap: "每个账号最多使用 20,000 款可见游戏计算交集，部分游戏库数据不完整。",
		problemCoopStore:        "暂时无法确认部分商店类别，结果保留联机支持情况未知的游戏。",
	},
	backlog: backlogText{
		title: "吃灰盘点与标注", annotation: "本机游戏标注", status: "游玩状态", statusUnset: "未设置",
		rating: "个人评分", unrated: "未评分",
		note: "下次游玩备注", tags: "自定义标签", unmarked: "暂无本机标注", overlap: "同一款游戏可能计入多个分类。",
		updatedAt:        "标注更新时间 · %s（本机）",
		updatedAtUnknown: "标注更新时间 · 暂无记录（本机）",
		notePlaceholder:  "记录游玩进度、攻略心得或下次打开提醒（最多 240 字）",
		noteDetail:       "仅保存在本机，最多 240 字。",
		tagsPlaceholder:  "例如：RPG, 联机, 周末短局",
		tagsDetail:       "支持中英文逗号或空格分隔多个标签，最多 8 个、每个最多 32 字，保存时自动去重。",
		invalidNote:      "个人备注需为有效文本且不超过 240 字。",
		invalidTags:      "最多填写 8 个标签，每个不超过 32 字（用逗号或空格分隔）。",
		invalidRating:    "个人评分请选择 1–5 星或未评分。",
		editBtn:          "编辑记录",
		addBtn:           "记录进度与短评",
		cancelEdit:       "收起编辑",
		save:             "保存标注", clear: "清除标注", confirmClear: "清除这款游戏的本机状态、评分、备注和标签？",
		saved: "已保存本机 Steam 游戏标注。", cleared: "已清除本机 Steam 游戏标注。",
		accountChanged: "Steam 账号已切换，请重新打开游戏详情再编辑标注。",
		activity: map[string]string{
			neverPlayed: "从未打开", triedUnder2h: "试水不足 2 小时",
			string(BacklogPlaying): "正在推进或近两周活跃", longTerm: "游玩至少 20 小时",
		},
		statuses: map[BacklogStatus]string{
			BacklogUnplayed: "未玩", BacklogPlaying: "正在推进", BacklogQueued: "待玩",
			BacklogPaused: "暂停", BacklogCompleted: "已通关", BacklogDropped: "已搁置",
		},
		pickFamiliar: "你之前玩过这款游戏。", pickRecent: "你在近两周玩过这款游戏。",
		pickTime: "已有游玩时长在你今晚的时间预算内。", pickPlaying: "你把这款游戏标记为正在推进。",
		pickQueued: "你已把这款游戏排入待玩清单。", pickPaused: "你把这款游戏标记为暂停。",
		pickUnplayed: "游戏库里还没打开过的一款游戏。", pickTried: "你在这款游戏上试水不足两小时。",
		pickLongTerm: "你已在这款游戏上投入至少 20 小时。", pickCompleted: "你之前把这款游戏标记为已通关。",
		pickRating: "你给了它 %d★。", pickTags: "匹配你的偏好标签。",
	},
}

func textFor(locale string) *text {
	language, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(locale, "_", "-")), "-")
	if language == "" || language == "zh" {
		return &chinese
	}
	return &english
}

func (t *text) message(issue problem, stale bool) string {
	if issue == "" {
		if stale {
			return t.stale
		}
		return ""
	}
	message := t.problems[issue]
	if message == "" {
		message = t.problems[problemResponse]
	}
	if stale {
		return t.stale + " " + message
	}
	return message
}

func (t *text) presence(p *player) string {
	if p != nil {
		if p.Playing != "" {
			return fmt.Sprintf(t.playing, p.Playing)
		}
		if p.PlayApp != 0 {
			return fmt.Sprintf(t.playing, t.gameName(p.PlayApp, ""))
		}
		if state := t.states[p.State]; state != "" {
			return state
		}
	}
	return t.unknown
}

func (t *text) gameName(appID uint32, name string) string {
	if name != "" {
		return name
	}
	return fmt.Sprintf(t.game, appID)
}

func (t *text) playtime(n uint64) string {
	if n < 60 {
		return fmt.Sprintf(t.minutes, n)
	}
	return fmt.Sprintf(t.hoursMinutes, n/60, n%60)
}
