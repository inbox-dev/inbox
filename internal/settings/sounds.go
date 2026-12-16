package settings

func defaultNotificationSounds() map[string]string {
	return map[string]string{
		"closed":    "settings/sounds/closed.wav",
		"error":     "settings/sounds/error.wav",
		"later":     "settings/sounds/later.wav",
		"needs-you": "settings/sounds/needs-you.wav",
		"review":    "settings/sounds/review.wav",
		"running":   "settings/sounds/started.wav",
		"your-todo": "settings/sounds/your-todo.wav",
	}
}
