package tui

type settingsModel struct {
	runtimeSettings           RuntimeSettings
	runtimeSettingsLoaded     bool
	runtimeSettingsLoading    bool
	runtimeSettingsBusy       bool
	runtimeSettingsError      string
	runtimeSettingsGeneration uint64
	runtimeModelPendingInput  string
	runtimeModelSetup         *setupModel
}
