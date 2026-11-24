package model

// UpdateProfileRequest: body PUT /users/me. PUT = mengganti SELURUH data profil,
// jadi name dan email dua-duanya wajib dikirim.
type UpdateProfileRequest struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// ChangePasswordRequest: body PATCH /users/me/password.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}
