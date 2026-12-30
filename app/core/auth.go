package core

import (
	"errors"
	"log"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

var (
	JWTClaimsNotValidError  = errors.New("invalid jwt claims")
	DefaultJwtSigningMethod = jwt.SigningMethodHS256
)

type AuthenticationToken struct {
	TokenContent string
	ExpiresAt    time.Time
}

// Hash a password for secure storage.
func HashPassword(plainPassword string) []byte {
	hashed, err := bcrypt.GenerateFromPassword([]byte(plainPassword), bcrypt.DefaultCost)
	if err != nil {
		log.Fatal(err)
	}
	return hashed
}

// Check whether the given plain password matches a hashed version.
func IsValidPassword(plainPassword string, hashedPassword []byte) bool {
	if err := bcrypt.CompareHashAndPassword(hashedPassword, []byte(plainPassword)); err != nil {
		return false
	}
	return true
}

func CreateAuthenticationToken(userID uuid.UUID, secretKey []byte, durationUntilExpiry time.Duration) (AuthenticationToken, error) {
	expiresAt := time.Now().Add(durationUntilExpiry)
	token := jwt.NewWithClaims(DefaultJwtSigningMethod, jwt.RegisteredClaims{
		Subject:   userID.String(),
		ExpiresAt: jwt.NewNumericDate(expiresAt),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		NotBefore: jwt.NewNumericDate(time.Now()),
	})
	tokenContent, err := token.SignedString(secretKey)
	return AuthenticationToken{
		TokenContent: tokenContent,
		ExpiresAt:    expiresAt,
	}, err
}

func ParseAuthenticationToken(token string, secretKey []byte) (uuid.UUID, error) {
	if token, err := jwt.ParseWithClaims(token, &jwt.RegisteredClaims{}, func(t *jwt.Token) (any, error) {
		return secretKey, nil
	},
		jwt.WithValidMethods([]string{DefaultJwtSigningMethod.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(3*time.Minute),
	); err != nil {
		return uuid.Nil, err
	} else {
		if claims, ok := token.Claims.(*jwt.RegisteredClaims); !ok {
			return uuid.Nil, JWTClaimsNotValidError
		} else {
			return uuid.Parse(claims.Subject)
		}
	}
}
